package web

import "embed"

// Dist contains the production Vite build of the Gateway UI.
//
//go:embed all:dist
var Dist embed.FS
