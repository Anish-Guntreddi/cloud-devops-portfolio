package api

import "embed"

// webFS holds the embedded dashboard assets served at "/".
//
//go:embed web/index.html
var webFS embed.FS
