package colabgpu

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Clip is one audio file to generate.
type Clip struct {
	Name    string  `json:"name"`
	Prompt  string  `json:"prompt"`
	Seconds float64 `json:"seconds"`
	Seed    int64   `json:"seed"`
}

// ProvenanceFile is written next to the audio: one row per clip.
const ProvenanceFile = "provenance.tsv"

var reClipName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ParseClips reads a prompts file: one clip per line as tab-separated
// name, prompt, seconds, seed. Blank lines and lines starting with # are skipped.
// The prompt may contain commas but not tabs.
func ParseClips(r io.Reader, minSeconds, maxSeconds float64) ([]Clip, error) {
	var clips []Clip
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			return nil, fmt.Errorf("prompts line %d: want name<TAB>prompt<TAB>seconds<TAB>seed, got %d fields", n, len(f))
		}
		c := Clip{Name: strings.TrimSpace(f[0]), Prompt: strings.TrimSpace(f[1])}
		if !reClipName.MatchString(c.Name) {
			return nil, fmt.Errorf("prompts line %d: name %q must be letters, digits, . _ - and not start with a symbol", n, c.Name)
		}
		if seen[c.Name] {
			return nil, fmt.Errorf("prompts line %d: name %q is used twice", n, c.Name)
		}
		seen[c.Name] = true
		if c.Prompt == "" {
			return nil, fmt.Errorf("prompts line %d: empty prompt", n)
		}
		var err error
		if c.Seconds, err = strconv.ParseFloat(strings.TrimSpace(f[2]), 64); err != nil || c.Seconds < minSeconds || c.Seconds > maxSeconds {
			return nil, fmt.Errorf("prompts line %d: seconds %q must be a number from %g to %g", n, f[2], minSeconds, maxSeconds)
		}
		if c.Seed, err = strconv.ParseInt(strings.TrimSpace(f[3]), 10, 64); err != nil || c.Seed < 0 {
			return nil, fmt.Errorf("prompts line %d: seed %q must be a whole number, 0 or more", n, f[3])
		}
		clips = append(clips, c)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(clips) == 0 {
		return nil, errors.New("prompts file has no clips")
	}
	return clips, nil
}

// ClipsJSON is the job file the notebook reads.
func ClipsJSON(clips []Clip) ([]byte, error) { return json.MarshalIndent(clips, "", " ") }

// UnpackClips extracts the NAME.wav of every clip, and merges the notebook's
// provenance rows into outDir/provenance.tsv (a re-run replaces a clip's row).
// It reads only those entries from the archive, so nothing can escape outDir.
func UnpackClips(zipPath, outDir string, clips []Clip) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		entries[f.Name] = f
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	for _, c := range clips {
		f := entries[c.Name+".wav"]
		if f == nil {
			return fmt.Errorf("the runtime returned no %s.wav", c.Name)
		}
		if err := extract(f, filepath.Join(outDir, c.Name+".wav")); err != nil {
			return err
		}
	}
	pf := entries[ProvenanceFile]
	if pf == nil {
		return errors.New("the runtime returned no " + ProvenanceFile)
	}
	rc, err := pf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		return err
	}
	return mergeProvenance(filepath.Join(outDir, ProvenanceFile), string(data))
}

func extract(f *zip.File, dst string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	part := dst + ".part"
	out, err := os.Create(part)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		_ = out.Close()
		_ = os.Remove(part)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(part)
		return err
	}
	return os.Rename(part, dst)
}

// mergeProvenance writes the notebook's header and rows to path, keeping rows
// already there for other files.
func mergeProvenance(path, fresh string) error {
	rows := func(s string) (header string, body []string) {
		for i, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
			if i == 0 {
				header = l
			} else if l != "" {
				body = append(body, l)
			}
		}
		return
	}
	header, body := rows(fresh)
	replaced := map[string]bool{}
	for _, l := range body {
		replaced[strings.SplitN(l, "\t", 2)[0]] = true
	}
	if old, err := os.ReadFile(path); err == nil {
		oldHeader, oldBody := rows(string(old))
		if oldHeader == header {
			var keep []string
			for _, l := range oldBody {
				if !replaced[strings.SplitN(l, "\t", 2)[0]] {
					keep = append(keep, l)
				}
			}
			body = append(keep, body...)
		}
	}
	return os.WriteFile(path, []byte(header+"\n"+strings.Join(body, "\n")+"\n"), 0o644)
}

// StableAudioPage is where the licence for the sfx weights is accepted, once.
const StableAudioPage = "https://huggingface.co/stabilityai/stable-audio-open-1.0"

// StableAudioProbe is a small file of the gated repository at the pinned revision.
const StableAudioProbe = StableAudioPage + "/resolve/f21265c1e2710b3bd2386596943f0007f55f802e/model_index.json"

// HFToken finds the Hugging Face sign-in the captain made with `hf auth login` (or
// HF_TOKEN). The value is only ever sent to Hugging Face and to the runtime; it
// is never printed or stored by this tool.
func HFToken() (string, error) {
	if t := strings.TrimSpace(os.Getenv("HF_TOKEN")); t != "" {
		return t, nil
	}
	home := os.Getenv("HF_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(h, ".cache", "huggingface")
	}
	if b, err := os.ReadFile(filepath.Join(home, "token")); err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b)), nil
	}
	return "", errors.New("no Hugging Face sign-in found: run 'hf auth login' with the account that accepted the licence at " + StableAudioPage)
}

// CheckStableAudioAccess asks Hugging Face, before any runtime is rented, whether
// token may download the gated Stable Audio Open weights.
func CheckStableAudioAccess(ctx context.Context, token, probe string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probe, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach Hugging Face: %w", redactErr(err))
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("Hugging Face refused the download (HTTP %d): accept the Stability AI Community License at %s while signed in as the account whose login 'hf auth login' holds, then run this again", resp.StatusCode, StableAudioPage)
	}
	return fmt.Errorf("Hugging Face answered HTTP %d for the access check", resp.StatusCode)
}

func redactErr(err error) error { return errors.New(redact(err.Error())) }
