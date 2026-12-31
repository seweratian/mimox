//go:build mimox_openwrt

package controlplane

import _ "embed"

//go:embed openwrt-engines.json
var openwrtEngines []byte

func init() { releasePins = readPins(openwrtEngines) }
