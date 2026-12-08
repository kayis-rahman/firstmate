# Colab GPU jobs

`bin/fm-colab-gpu.sh` runs 3D and video models on an on-demand Google Colab GPU, from any project.
Run `bin/fm-colab-gpu.sh --help` for commands and options.

## Setup

Sign in the official `colab` CLI once so that `colab usage` works.
Build the helper with `bin/fm-go-pilot-build.sh`.

```sh
bin/fm-colab-gpu.sh mesh    --input subject.png --out mesh.glb
bin/fm-colab-gpu.sh texture --input subject.png --out textured.glb
bin/fm-colab-gpu.sh video   --input frame.png --prompt "..." --out clip.mp4
bin/fm-colab-gpu.sh sweep
```

## Runtime lifecycle

A job starts its own runtime and, on success, leaves it warm for 5 idle minutes unless `--stop` is given.
Pass `--reuse` to run the next job on the warm runtime.
Any error or interruption stops the runtime at once.
The idle timer is a detached process on this machine, so a job that is killed is still cleaned up.
It cannot act while this machine is asleep or off, so run `sweep` after a crash or a long sleep.
`sweep` stops only runtimes whose names start with `fmgpu-`.

## Saved setup

Each model's install steps and run steps are the notebooks in `go/internal/colabgpu/notebooks/`.
Model weights are downloaded onto each new runtime and reused only while it is warm.
Google Drive is not used as a cache because mounting it needs a browser consent on every new runtime.

## 3D jobs

`mesh` and `texture` run Microsoft TRELLIS.2 through ComfyUI's built-in nodes, on an L4 unless `--gpu a100` is given.
`texture` does not paint an existing mesh file.
It rebuilds the shape from the image, and the same image, `--seed` and `--faces` give the same shape as `mesh`.
Microsoft's own code is not used because it needs NVIDIA's `nvdiffrast`, whose licence allows non-commercial use only.

## Models and licences

| Job | Source | Licence |
| --- | --- | --- |
| all | ComfyUI v0.47.5 | GPL-3.0 |
| mesh, texture | `Comfy-Org/TRELLIS.2` revision `430a9d09`, repackaged from `microsoft/TRELLIS.2-4B` | MIT |
| mesh, texture | DINOv3 ViT-L image encoder, bundled in `Comfy-Org/TRELLIS.2` | [DINOv3 License](https://ai.meta.com/resources/models-and-libraries/dinov3-license/) |
| mesh, texture | `Comfy-Org/BiRefNet` revision `884af709` | MIT |
| video | `Comfy-Org/Wan_2.2_ComfyUI_Repackaged`, I2V 14B FP8 | Apache-2.0 |
| video | lightx2v 4-step LoRAs from the same repository | Apache-2.0 |

The DINOv3 License allows commercial use, forbids military and other trade-controlled uses, and binds anyone who uses the weights.
