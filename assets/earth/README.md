# Earth textures (Earth mode globe)

| File | Source | License |
|---|---|---|
| `day.jpg` | NASA Visible Earth, Blue Marble: Next Generation ("Whole world - land and oceans", via Wikimedia Commons), scaled to 4096×2048 | Public domain (NASA) |
| `detail/<column>_<row>.webp` | The same image at 24000×12000 ("Whole world - land and oceans 12000", via Wikimedia Commons), cut into 24×12 tiles of 1000×1000 (15°), WebP quality 72; tiles of nothing but ocean are left out and listed in `lib/ui/earth/detail.dart` | Public domain (NASA) |
| `night.jpg` | NASA Earth Observatory, Black Marble "The earth at night" (via Wikimedia Commons), greyscale, 2048×1024 | Public domain (NASA) |
| `clouds.jpg` | Solar System Scope, "8k earth clouds" (https://www.solarsystemscope.com/textures/, via Wikimedia Commons), greyscale, 2048×1024 | CC BY 4.0 — credit: Solar System Scope |

Rendered by `shaders/earth.frag`; the ocean colour of `day.jpg` (RGB 11,10,50) is detected and replaced by the shader's own ocean.
