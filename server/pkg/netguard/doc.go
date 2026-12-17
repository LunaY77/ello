// Package netguard enforces Loopback, LAN, and Tailscale network boundaries,
// single-decode file:// and outbound HTTP/URL anti-smuggling guards, unified
// SSRF/DNS-rebinding-safe DialContext and HTTP transport hardening, and a
// pure-stdlib Tailscale LocalAPI WhoIs client.
package netguard
