// Package migrations は goose の migration（SQL）をバイナリに埋め込むのだ。
package migrations

import "embed"

// FS はこのディレクトリの *.sql を持つのだ。
//
//go:embed *.sql
var FS embed.FS
