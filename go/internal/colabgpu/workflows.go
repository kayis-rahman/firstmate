package colabgpu

import "encoding/json"

// ComfyUI "API format" graphs. A link is [node id, output index].

type node struct {
	ClassType string         `json:"class_type"`
	Inputs    map[string]any `json:"inputs"`
}

func link(id string, output int) []any { return []any{id, output} }

// ModelWorkflow is ComfyUI's TRELLIS.2 image-to-3D template at 1024 resolution:
// structure, then shape at 512, then shape upsampled to 1024, remeshed and
// simplified to at most faces triangles (0 keeps them all). With texture it also
// generates PBR materials and bakes them, plus a normal map, onto that shape.
// The same image, seed and faces give the same shape with or without texture.
func ModelWorkflow(seed int64, faces int, texture bool) ([]byte, error) {
	sample := func(model, stage string, steps int, cfg float64, scheduler string) node {
		return node{"KSampler", map[string]any{"model": link(model, 0), "positive": link(stage, 0), "negative": link(stage, 1),
			"latent_image": link(stage, 2), "seed": seed, "steps": steps, "cfg": cfg, "sampler_name": "euler", "scheduler": scheduler, "denoise": 1.0}}
	}
	// guided keeps classifier-free guidance to the early part of sampling and rescales it.
	guided := func(g map[string]node, name string, end, rescale float64) {
		g[name+"_cfg"] = node{"CFGOverride", map[string]any{"model": link("unet", 0), "cfg": 1.0, "start_percent": end, "end_percent": 1.0}}
		g[name] = node{"RescaleCFG", map[string]any{"model": link(name+"_cfg", 0), "multiplier": rescale}}
	}
	g := map[string]node{
		"unet":      {"UNETLoader", map[string]any{"unet_name": "trellis_2_bf16.safetensors", "weight_dtype": "default"}},
		"vision":    {"CLIPVisionLoader", map[string]any{"clip_name": "dino_v3_vit_l.safetensors"}},
		"shape_vae": {"VAELoader", map[string]any{"vae_name": "trellis_2_shape_vae_bf16.safetensors"}},
		"bg_model":  {"LoadBackgroundRemovalModel", map[string]any{"bg_removal_name": "birefnet.safetensors"}},
		"image":     {"LoadImage", map[string]any{"image": "in.png"}},
		"mask":      {"RemoveBackground", map[string]any{"bg_removal_model": link("bg_model", 0), "image": link("image", 0)}},
		"crop": {"ImageCropToMask", map[string]any{"images": link("image", 0), "masks": link("mask", 0),
			"width": 1024, "height": 1024, "pad_factor": 1.1, "grow_mask": 0, "background": "#000000"}},
		"cond":          {"Trellis2Conditioning", map[string]any{"clip_vision_model": link("vision", 0), "image": link("crop", 0)}},
		"empty":         {"EmptyTrellis2LatentStructure", map[string]any{"batch_size": 1}},
		"structure_mod": {"ModelSamplingSD3", map[string]any{"model": link("structure_cfg_rescaled", 0), "shift": 5.0}},
		"structure": {"KSampler", map[string]any{"model": link("structure_mod", 0), "positive": link("cond", 0), "negative": link("cond", 1),
			"latent_image": link("empty", 0), "seed": seed, "steps": 12, "cfg": 7.5, "sampler_name": "euler", "scheduler": "normal", "denoise": 1.0}},
		"voxel":       {"VaeDecodeStructureTrellis2", map[string]any{"samples": link("structure", 0), "vae": link("shape_vae", 0), "resolution": "32"}},
		"shape_stage": {"Trellis2ShapeStage", map[string]any{"positive": link("cond", 0), "negative": link("cond", 1), "voxel": link("voxel", 0)}},
		"shape_low":   sample("shape_guided", "shape_stage", 20, 7.5, "normal"),
		"upsample": {"Trellis2UpsampleStage", map[string]any{"positive": link("shape_stage", 0), "negative": link("shape_stage", 1),
			"shape_latent": link("shape_low", 0), "vae": link("shape_vae", 0), "target_resolution": 1024}},
		"shape": sample("shape_guided", "upsample", 12, 7.5, "simple"),
		"raw":   {"VaeDecodeShapeTrellis", map[string]any{"samples": link("shape", 0), "vae": link("shape_vae", 0)}},
		"remesh": {"RemeshMesh", map[string]any{"mesh": link("raw", 0), "resolution": 768, "sign_mode": "solid", "sign_mode.fill": 20.0,
			"sign_mode.qef": false, "band": 1.0, "project_back": 0.0, "fix_poles": false, "smooth_iters": 20,
			"drop_small_components": 0.01, "precluster_max_verts": 20000000}},
		"small":  {"DecimateMesh", map[string]any{"mesh": link("remesh", 0), "target_face_count": faces, "placement_mode": "midpoint"}},
		"smooth": {"MeshSmoothNormals", map[string]any{"mesh": link("small", 0), "crease_angle": 180.0}},
		"save":   {"SaveGLB", map[string]any{"mesh": link("smooth", 0), "filename_prefix": "fm/model"}},
	}
	guided(g, "structure_cfg_rescaled", 0.667, 0.7)
	guided(g, "shape_guided", 0.769, 0.5)
	if texture {
		g["tex_vae"] = node{"VAELoader", map[string]any{"vae_name": "trellis_2_texture_vae_bf16.safetensors"}}
		g["tex_stage"] = node{"Trellis2TextureStage", map[string]any{"positive": link("upsample", 0), "negative": link("upsample", 1), "shape_latent": link("shape", 0)}}
		g["tex"] = sample("unet", "tex_stage", 12, 1.0, "normal")
		g["colors"] = node{"VaeDecodeTextureTrellis", map[string]any{"samples": link("tex", 0), "vae": link("tex_vae", 0), "shape_subdivides": link("raw", 1)}}
		g["uv"] = node{"UnwrapMesh", map[string]any{"mesh": link("smooth", 0), "segmenter": "pec", "resolution": 2048, "padding": 1, "weld_distance": 0.0002}}
		g["bake"] = node{"BakeTextureFromVoxel", map[string]any{"mesh": link("uv", 0), "voxel_colors": link("colors", 0), "texture_size": 2048, "reference_mesh": link("raw", 0)}}
		g["normals"] = node{"BakeNormalMapFromMesh", map[string]any{"low_poly": link("uv", 0), "high_poly": link("remesh", 0), "resolution": 2048, "cage_distance": 0.05, "ignore_backfaces": true}}
		g["painted"] = node{"ApplyTextureToMesh", map[string]any{"mesh": link("uv", 0), "base_color": link("bake", 0),
			"metallic": link("bake", 1), "roughness": link("bake", 2), "normal_map": link("normals", 0)}}
		g["painted_smooth"] = node{"MeshSmoothNormals", map[string]any{"mesh": link("painted", 0), "crease_angle": 180.0}}
		g["save"] = node{"SaveGLB", map[string]any{"mesh": link("painted_smooth", 0), "filename_prefix": "fm/model"}}
	}
	return json.MarshalIndent(g, "", " ")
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
