package colabgpu

import "encoding/json"

// ComfyUI "API format" graphs. A link is [node id, output index].

type node struct {
	ClassType string         `json:"class_type"`
	Inputs    map[string]any `json:"inputs"`
}

func link(id string, output int) []any { return []any{id, output} }

// MeshWorkflow is ComfyUI's Hunyuan3D 2.1 image-to-shape graph, simplified to
// at most faces triangles (0 keeps the raw surface, often 400k+).
func MeshWorkflow(seed int64, faces int) ([]byte, error) {
	return json.MarshalIndent(map[string]node{
		"ckpt":   {"ImageOnlyCheckpointLoader", map[string]any{"ckpt_name": "hunyuan_3d_v2.1.safetensors"}},
		"image":  {"LoadImage", map[string]any{"image": "in.png"}},
		"vision": {"CLIPVisionEncode", map[string]any{"clip_vision": link("ckpt", 1), "image": link("image", 0), "crop": "none"}},
		"cond":   {"Hunyuan3Dv2Conditioning", map[string]any{"clip_vision_output": link("vision", 0)}},
		"model":  {"ModelSamplingAuraFlow", map[string]any{"model": link("ckpt", 0), "shift": 1.0}},
		"latent": {"EmptyLatentHunyuan3Dv2", map[string]any{"resolution": 4096, "batch_size": 1}},
		"sample": {"KSampler", map[string]any{"model": link("model", 0), "positive": link("cond", 0), "negative": link("cond", 1),
			"latent_image": link("latent", 0), "seed": seed, "steps": 30, "cfg": 5.0, "sampler_name": "euler", "scheduler": "normal", "denoise": 1.0}},
		"voxel": {"VAEDecodeHunyuan3D", map[string]any{"samples": link("sample", 0), "vae": link("ckpt", 2), "num_chunks": 8000, "octree_resolution": 256}},
		"mesh":  {"VoxelToMesh", map[string]any{"voxel": link("voxel", 0), "algorithm": "surface net", "threshold": 0.6}},
		"small": {"DecimateMesh", map[string]any{"mesh": link("mesh", 0), "target_face_count": faces, "placement_mode": "midpoint"}},
		"save":  {"SaveGLB", map[string]any{"mesh": link("small", 0), "filename_prefix": "fm/mesh"}},
	}, "", " ")
}

// Video describes one Wan 2.2 image-to-video clip.
type Video struct {
	Prompt, Negative      string
	Width, Height, Frames int
	Full                  bool // 20 steps without the 4-step LoRAs
	Seed                  int64
}

// Workflow is ComfyUI's Wan 2.2 14B image-to-video graph: the high-noise model
// runs the first half of the steps and the low-noise model the rest.
func (v Video) Workflow() ([]byte, error) {
	steps, cfg := 4, 1.0
	if v.Full {
		steps, cfg = 20, 3.5
	}
	g := map[string]node{
		"clip":  {"CLIPLoader", map[string]any{"clip_name": "umt5_xxl_fp8_e4m3fn_scaled.safetensors", "type": "wan"}},
		"vae":   {"VAELoader", map[string]any{"vae_name": "wan_2.1_vae.safetensors"}},
		"pos":   {"CLIPTextEncode", map[string]any{"clip": link("clip", 0), "text": v.Prompt}},
		"neg":   {"CLIPTextEncode", map[string]any{"clip": link("clip", 0), "text": v.Negative}},
		"image": {"LoadImage", map[string]any{"image": "in.png"}},
		"i2v": {"WanImageToVideo", map[string]any{"positive": link("pos", 0), "negative": link("neg", 0), "vae": link("vae", 0),
			"width": v.Width, "height": v.Height, "length": v.Frames, "batch_size": 1, "start_image": link("image", 0)}},
		"decode": {"VAEDecode", map[string]any{"samples": link("sample_low", 0), "vae": link("vae", 0)}},
		"video":  {"CreateVideo", map[string]any{"images": link("decode", 0), "fps": 16.0}},
		"save":   {"SaveVideo", map[string]any{"video": link("video", 0), "filename_prefix": "fm/video", "format": "mp4", "format.codec": "h264"}},
	}
	for _, half := range []string{"high", "low"} {
		g["unet_"+half] = node{"UNETLoader", map[string]any{"unet_name": "wan2.2_i2v_" + half + "_noise_14B_fp8_scaled.safetensors", "weight_dtype": "default"}}
		model := link("unet_"+half, 0)
		if !v.Full {
			g["lora_"+half] = node{"LoraLoaderModelOnly", map[string]any{"model": model, "strength_model": 1.0,
				"lora_name": "wan2.2_i2v_lightx2v_4steps_lora_v1_" + half + "_noise.safetensors"}}
			model = link("lora_"+half, 0)
		}
		g["shift_"+half] = node{"ModelSamplingSD3", map[string]any{"model": model, "shift": 5.0}}
	}
	sampler := func(half, noise, leftover string, latent []any, start, end int) node {
		return node{"KSamplerAdvanced", map[string]any{"model": link("shift_"+half, 0), "positive": link("i2v", 0), "negative": link("i2v", 1),
			"latent_image": latent, "add_noise": noise, "noise_seed": v.Seed, "steps": steps, "cfg": cfg, "sampler_name": "euler",
			"scheduler": "simple", "start_at_step": start, "end_at_step": end, "return_with_leftover_noise": leftover}}
	}
	g["sample_high"] = sampler("high", "enable", "enable", link("i2v", 2), 0, steps/2)
	g["sample_low"] = sampler("low", "disable", "disable", link("sample_high", 0), steps/2, 10000)
	return json.MarshalIndent(g, "", " ")
}
