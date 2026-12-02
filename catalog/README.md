# llbox recipe catalog

The default catalog llbox nodes can install from. llbox reads
`index.yaml` over HTTPS (raw file from the default branch) and fetches each
recipe it lists, checking the `sha256` pin.

- `recipes/<id>/recipe.yaml` — one recipe per folder. The built-in recipes
  (llama.cpp, vLLM, SGLang, ComfyUI) are copied here from
  `internal/catalog/builtin/`; others (tagged `community`) live only here.
- `index.yaml` is generated. After changing or adding a recipe run:

  ```
  go run ./scripts/gencatalog
  ```

  `go test ./internal/catalog` fails when this folder is out of date, and
  plans every recipe against Linux/NVIDIA, macOS and Windows machines.

`scripts/build.sh` makes it the default catalog of every build
(`https://raw.githubusercontent.com/amenyxia/llbox/main/catalog/index.yaml`).
Point a fork's builds at its own copy with `LLBOX_CATALOG_URL=… scripts/build.sh`,
or build without one with `LLBOX_CATALOG_URL= scripts/build.sh`.
Any node can also add catalogs under Settings → Catalogs.

Unsloth Studio is marked `community`: it hasn't been run through a full
install by llbox yet.
