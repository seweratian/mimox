# Goja, patched for MimoX

This is `github.com/dop251/goja` at `v0.0.0-20261125210501-5e92a7e24d0c`
(MIT, see `LICENSE`), used by the control plane through a `replace` in
`controlplane/go.mod`. Tests, test data and the `goja` command were left out.
`mimox.patch` is the whole difference from upstream; every changed line
carries a `MimoX patch` comment.

## Why

Override scripts are untrusted input to `mimoxd`. Upstream Goja has no
bound on string length, and three of its designs let one statement run or
allocate without limit before an interrupt can be served:

- `a + b` builds a rope that records only its length. Thirty doublings of
  a 1 KiB string make a 1 TiB rope from thirty small nodes; the first
  comparison, property key or method that reads its characters then
  allocates all of it in one Go call, and the process dies of OOM.
- `repeat`, `padStart`, `padEnd`, `concat`, `join`, `replace` and
  `JSON.stringify` build their result in one Go call.
- `JSON.stringify` walks an array in one Go loop, holes included, without
  looking at `Runtime.Interrupt`: a timeout waits for it to finish.

## What

`MaxStringLength` (default `1 << 29` UTF-16 code units, as V8) bounds every
string a script builds. `scriptjs` sets it to its 16 MB output limit.
Past it, these throw `RangeError: Invalid string length`:

- `toStringLen`, which already guarded negative lengths, also refuses
  lengths over the bound; its callers include template literals and
  `String.prototype.concat`;
- all four `Concat` implementations, before a rope is made, and before
  two strings passed in from Go (`importedString`, not yet scanned) are
  joined in Go;
- every `StringBuilder` write and `Grow`, which is how `join`, `replace`,
  rope flattening and most other built-ins build strings (the
  `unicodeStringBuilder` that `repeat` and `pad` use directly is sized
  through `toStringLen` already);
- `repeat`, `padStart`/`padEnd` and `concat` on ASCII strings, which use a
  `strings.Builder` sized up front;
- `JSON.stringify`, before each value, on the output written so far.

`JSON.stringify` also stops on `Runtime.Interrupt` before each value
(`vm.checkInterrupt`, which the VM loop now shares). Its walk over an array
is one Go loop that visits every index, holes included, so a script's
timeout or memory monitor would otherwise wait for it to finish.

## Upgrading Goja

1. Copy the new upstream module here without `*_test.go`, `testdata`, the
   `goja` command and the `extract_*` scripts.
2. Apply `mimox.patch` (`git apply --directory=controlplane/third_party/goja`)
   and resolve any conflict so every site above is still bounded.
3. Regenerate `mimox.patch`, update the version above and in
   `controlplane/go.mod`, and run the `adapter/scriptjs` tests, which fail
   if any bound is missing.
