// Package examples embeds the preset configs in this directory, so tests can
// validate them against the real-schema fixtures and tools/mkdemo can build
// demo configs from them. The YAML files are the documentation; this package
// only makes them loadable.
package examples

import "embed"

// Files holds webhook-relay.yaml and llm-gateway.yaml.
//
//go:embed *.yaml
var Files embed.FS

// Preset file names.
const (
	WebhookRelay = "webhook-relay.yaml"
	LLMGateway   = "llm-gateway.yaml"
)
