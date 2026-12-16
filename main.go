package main

import (
	"github.com/ocman/ocman/internal/app"
	"github.com/ocman/ocman/internal/mcpskills"
)

// version is overridden at build time via -ldflags='-X main.version=...'.
var version = "dev"

func main() {
	app.Run(version, mcpskills.Catalog())
}
