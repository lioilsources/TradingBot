// Package notebookfiles embeds the declarative notebook configuration
// (systemd units, drop-ins, config files) that `tb notebook install` copies.
package notebookfiles

import "embed"

// FS holds every file of deploy/notebook except Go sources.
//
//go:embed *.service *.timer *.conf *.txt earlyoom worker.env.example
var FS embed.FS
