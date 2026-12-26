// Package safefs is the canonical filesystem safety foundation shared across
// Ello server packages. It centralizes:
//   - Windows/cross-platform path smuggling validation (extended device and NT
//     object prefixes \\?\, \\.\, \??\, UNC paths, drive-relative paths, NTFS
//     Alternate Data Streams, trailing dots/spaces, and reserved Windows device
//     names including space-padded variants such as "CON .txt").
//   - Cross-platform symlink and Windows NTFS Directory Junction / reparse-point
//     detection (including dangling junctions) without following links.
//   - Go 1.25 os.OpenRoot directory sandbox confinement (Sandbox).
//   - Atomic secret-file publication, shared-delete file opening
//     (OpenReadShared) for safe concurrent atomic replacement on Windows, and
//     strict owner-only ACL enforcement (0600 on Unix; protected user-SID DACL
//     on Windows with fail-closed error propagation).
//   - Canonical hashed per-session scratch directory resolution (ScratchDirFor)
//     shared across session visuals and workbench runtime services.
package safefs
