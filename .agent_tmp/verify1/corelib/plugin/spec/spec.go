// Package spec is the public plugin-authoring document.
// Hub and the desktop both embed this file. There is no second copy.
package spec

import _ "embed"

// Markdown is the authoring document served at /docs/maclaw_plugin.
//
//go:embed maclaw_plugin.md
var Markdown []byte
