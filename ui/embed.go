package ui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// BotAvatar reads the same PNG offered by the dashboard photo picker.
func BotAvatar() ([]byte, error) {
	return distFS.ReadFile("dist/logo-512x512.png")
}

// DistFS returns the embedded frontend filesystem rooted at the dist/ directory.
func DistFS() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}
