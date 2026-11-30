// Package fsperm restricts llbox's data directory to its owner. The
// directory holds password/key hashes, sessions and secrets, so other local
// users must not be able to read it on any OS.
package fsperm
