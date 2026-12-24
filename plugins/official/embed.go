// Package official contains the first-party modules shipped with the client.
// Only these embedded resources can be installed without an external signature.
package official

import "embed"

//go:embed */manifest.json */index.ts
var Modules embed.FS
