// Package web embeds the page.
package web

import "embed"

//go:embed index.html verwalten.html mcp.js manifest.webmanifest icon.svg
var Files embed.FS
