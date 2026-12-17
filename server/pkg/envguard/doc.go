// Package envguard scrubs sensitive host credentials (LLM API keys, cloud
// credentials, GitHub/Git tokens, database URLs, and Ello internal secrets)
// from subprocess environments while preserving explicit caller overrides.
package envguard
