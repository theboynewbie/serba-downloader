package web

import "embed"

// FS embeds the HTML templates and static assets for Serba Download.
//
//go:embed templates/* static/*
var FS embed.FS
