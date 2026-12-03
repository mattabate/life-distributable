package main

import "crypto/tls"

// hubTLS: TLS 1.3 only, so every handshake offers Go's default hybrid
// post-quantum key exchange (X25519MLKEM768) first; a TLS 1.2 client could
// only get classical key exchange. A client that supports the hybrid (Go
// 1.24+, URLSession on iOS/macOS 26, Chrome, OpenSSL 3.5+) gets it; an older
// TLS 1.3 client still connects on X25519. CurvePreferences stays nil: Go's
// default list puts the hybrid first.
func hubTLS() *tls.Config { return &tls.Config{MinVersion: tls.VersionTLS13} }
