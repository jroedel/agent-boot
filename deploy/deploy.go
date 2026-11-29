// Package deploy carries the files a machine needs, inside the binary, so
// that a downloaded program can install itself with nothing beside it
// (docs/08-install-update-and-releases.md, "Installing"): the systemd user
// unit and the documented example config.
//
// The files stay where a person reads them, in deploy/, and are embedded
// from there; a test makes sure the example config always loads.
package deploy

import _ "embed"

// Unit is deploy/systemd/agent-boot.service. Its ExecStart names
// %h/.local/bin/agent-boot; the installer writes the path it actually
// installed to.
//
//go:embed systemd/agent-boot.service
var Unit string

// ExampleConfig is deploy/config.example.toml.
//
//go:embed config.example.toml
var ExampleConfig string
