// Command fm-colab-gpu runs 3D and video models on an on-demand Colab GPU.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/firstmate/firstmate/internal/colabgpu"
)

const usage = `Usage: fm-colab-gpu.sh <command> [options]

Run a model on an on-demand Colab GPU. The runtime starts for the job, stays warm
for 5 idle minutes, then stops. Any error or interruption stops it at once.

Commands:
  mesh     --input IMAGE --out MESH.glb                TRELLIS.2 shape
  texture  --input IMAGE --out TEXTURED.glb            TRELLIS.2 shape with PBR texture
  video    --input IMAGE --prompt TEXT --out CLIP.mp4  Wan 2.2 I2V 14B FP8
  sweep    [--force]                                   list runtimes, stop this tool's own

Job options:
  --gpu l4|a100      accelerator (default l4)
  --reuse            run on this tool's warm runtime instead of refusing to start
  --stop             stop the runtime as soon as the job ends
  --timeout D        give up and stop after this long (default 45m, video 90m)
  --seed N           random seed (default 1)

Mesh and texture options:
  --faces N          simplify to at most N triangles (default 40000; 0 keeps all)
texture does not paint a mesh file: it rebuilds the shape from the image, and the
same image, --seed and --faces give the same shape as mesh.

Video options:
  --size WxH         default 832x480, multiples of 16
  --frames N         default 81 (about 5 s at 16 fps); 4n+1
  --full             20 steps instead of the 4-step LoRA (about 5x slower)
  --negative TEXT    negative prompt (only used with --full)

Images are PNG or JPEG. For mesh and texture, use one subject; the background is removed.
Needs a signed-in colab CLI ('colab usage' must work). See docs/colab-gpu.md.
`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	// A caller that closes our output must not kill us before the runtime stops.
	signal.Ignore(syscall.SIGPIPE)
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Print(usage)
			return
		}
		fmt.Fprintln(os.Stderr, "fm-colab-gpu:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		return flag.ErrHelp
	}
	command := args[0]
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.Usage = func() {}
	input := fs.String("input", "", "")
	out := fs.String("out", "", "")
	gpu := fs.String("gpu", "", "")
	reuse := fs.Bool("reuse", false, "")
	stop := fs.Bool("stop", false, "")
	force := fs.Bool("force", false, "")
	timeout := fs.Duration("timeout", 0, "")
	seed := fs.Int64("seed", 1, "")
	prompt := fs.String("prompt", "", "")
	negative := fs.String("negative", "", "")
	size := fs.String("size", "832x480", "")
	frames := fs.Int("frames", 81, "")
	full := fs.Bool("full", false, "")
	faces := fs.Int("faces", 40000, "")
	session := fs.String("session", "", "")
	idle := fs.Duration("idle", colabgpu.DefaultIdle, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	tool, err := newTool(*idle)
	if err != nil {
		return err
	}
	switch command {
	case "sweep":
		return tool.Sweep(ctx, *force)
	case "reap": // internal: the detached idle timer
		return tool.Reap(*session)
	case "mesh", "texture", "video":
	default:
		return fmt.Errorf("unknown command %q (see --help)", command)
	}

	if *input == "" || *out == "" {
		return errors.New("--input and --out are required")
	}
	work, err := os.MkdirTemp("", "fm-colab-gpu-in-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	outPath, err := filepath.Abs(*out)
	if err != nil {
		return err
	}
	job := colabgpu.Job{Notebook: "trellis", Reuse: *reuse, Stop: *stop}
	if job.GPU, err = pickGPU(*gpu); err != nil {
		return err
	}
	limit, ext := 45*time.Minute, ".glb"

	// addImage re-encodes to PNG so the runtime always gets what it expects.
	addImage := func(src string) error {
		dst := filepath.Join(work, "in.png")
		job.Inputs = append(job.Inputs, colabgpu.File{Local: dst, Remote: "/content/in.png"})
		return toPNG(src, dst)
	}
	addWorkflow := func(data []byte, err error) error {
		if err != nil {
			return err
		}
		dst := filepath.Join(work, "workflow.json")
		job.Inputs = append(job.Inputs, colabgpu.File{Local: dst, Remote: "/content/workflow.json"})
		return os.WriteFile(dst, data, 0o600)
	}
	switch command {
	case "mesh", "texture":
		if err := addImage(*input); err != nil {
			return err
		}
		if err := addWorkflow(colabgpu.ModelWorkflow(*seed, *faces, command == "texture")); err != nil {
			return err
		}
	case "video":
		job.Notebook, limit, ext = "video", 90*time.Minute, ".mp4"
		v := colabgpu.Video{Prompt: *prompt, Negative: *negative, Frames: *frames, Full: *full, Seed: *seed}
		if n, err := fmt.Sscanf(*size, "%dx%d", &v.Width, &v.Height); err != nil || n != 2 || v.Width < 16 || v.Height < 16 || v.Width%16 != 0 || v.Height%16 != 0 {
			return fmt.Errorf("--size %q must be WxH in multiples of 16", *size)
		}
		if v.Frames < 5 || v.Frames%4 != 1 {
			return errors.New("--frames must be 4n+1, at least 5")
		}
		if v.Prompt == "" {
			return errors.New("video needs --prompt")
		}
		if err := addImage(*input); err != nil {
			return err
		}
		if err := addWorkflow(v.Workflow()); err != nil {
			return err
		}
	}
	if !strings.EqualFold(filepath.Ext(outPath), ext) {
		return fmt.Errorf("--out for %s must end in %s", command, ext)
	}
	job.Output = colabgpu.File{Local: outPath, Remote: "/content/out" + ext}
	if *timeout > 0 {
		limit = *timeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return tool.Run(ctx, job)
}

func newTool(idle time.Duration) (*colabgpu.Tool, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	state := os.Getenv("FM_COLAB_GPU_STATE")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		state = filepath.Join(home, ".cache", "fm-colab-gpu")
	}
	bin := os.Getenv("FM_COLAB_BIN")
	if bin == "" {
		bin = "colab"
	}
	// Test seam: shorten the idle window. The reaper gets it back via --idle.
	if v := os.Getenv("FM_COLAB_GPU_IDLE"); v != "" && idle == colabgpu.DefaultIdle {
		if idle, err = time.ParseDuration(v); err != nil {
			return nil, fmt.Errorf("FM_COLAB_GPU_IDLE: %w", err)
		}
	}
	return &colabgpu.Tool{Colab: bin, StateDir: state, Self: self, Idle: idle, Log: os.Stderr}, nil
}

// pickGPU returns the asked accelerator. Every job fits an L4; an A100 is used
// only when asked.
func pickGPU(asked string) (string, error) {
	switch strings.ToUpper(asked) {
	case "", "L4":
		return "L4", nil
	case "A100":
		return "A100", nil
	}
	return "", fmt.Errorf("--gpu %s is not allowed (use l4 or a100)", asked)
}

func toPNG(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return fmt.Errorf("%s is not a PNG or JPEG image: %w", src, err)
	}
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(out, img), out.Close())
}
