# Colab GPU jobs

`bin/fm-colab-gpu.sh` runs 3D, video and audio models on an on-demand Google Colab GPU, from any project.
Run `bin/fm-colab-gpu.sh --help` for commands and options.

## Setup

Sign in the official `colab` CLI once so that `colab usage` works.
Build the helper with `bin/fm-go-pilot-build.sh`.

```sh
bin/fm-colab-gpu.sh mesh    --input subject.png --out mesh.glb
bin/fm-colab-gpu.sh texture --input subject.png --out textured.glb
bin/fm-colab-gpu.sh video   --input frame.png --prompt "..." --out clip.mp4
bin/fm-colab-gpu.sh music   --prompts beds.tsv --out beds/
bin/fm-colab-gpu.sh sfx     --prompts fx.tsv --out fx/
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

## Audio jobs

`music` (ACE-Step 1.5) and `sfx` (Stable Audio Open 1.0) take a prompts file and write one WAV per line into `--out`, on one runtime, a T4 unless `--gpu l4|a100` is given.
Each line is tab-separated: `name`, `prompt`, `seconds`, `seed`; blank lines and lines starting with `#` are skipped.
`music` allows 5 to 300 seconds a clip and renders instrumentals only; `sfx` allows 1 to 47 seconds.
The same prompt, seconds and seed give the same clip on the same model revision.

`--out` also gets `provenance.tsv`: per file the model, its exact version, licence, prompt, seed, seconds and date, for AI disclosure labels.
A re-run replaces the rows of the files it makes and keeps the others.

`sfx` weights are gated on Hugging Face.
Accept the Stability AI Community License once, signed in as the account that will download, at <https://huggingface.co/stabilityai/stable-audio-open-1.0>, then run `hf auth login` (or set `HF_TOKEN`).
The licence is free under 1 million US dollars of annual revenue; accepting it is the account holder's confirmation that this holds.
The tool checks access before renting a runtime, uploads the token only to that runtime for the one download, deletes it there at once, and never prints it; use a read-only token.
Audio is one-shot like the other jobs, never a standing service.

## Models and licences

| Job | Source | Licence |
| --- | --- | --- |
| all | ComfyUI v0.47.5 | GPL-3.0 |
| mesh, texture | `Comfy-Org/TRELLIS.2` revision `430a9d09`, repackaged from `microsoft/TRELLIS.2-4B` | MIT |
| mesh, texture | DINOv3 ViT-L image encoder, bundled in `Comfy-Org/TRELLIS.2` | [DINOv3 License](https://ai.meta.com/resources/models-and-libraries/dinov3-license/) |
| mesh, texture | `Comfy-Org/BiRefNet` revision `884af709` | MIT |
| video | `Comfy-Org/Wan_2.2_ComfyUI_Repackaged`, I2V 14B FP8 | Apache-2.0 |
| video | lightx2v 4-step LoRAs from the same repository | Apache-2.0 |
| music | `ACE-Step/ACE-Step-1.5` v0.1.8 code, `ACE-Music/Ace-Step1.5` revision `19671f40` turbo weights | MIT |
| sfx | `stabilityai/stable-audio-open-1.0` revision `f21265c1`, diffusers `StableAudioPipeline` | [Stability AI Community License](https://huggingface.co/stabilityai/stable-audio-open-1.0/blob/main/LICENSE.md) |

The DINOv3 License allows commercial use, forbids military and other trade-controlled uses, and binds anyone who uses the weights.
