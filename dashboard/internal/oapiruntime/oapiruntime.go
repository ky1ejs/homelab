// Package oapiruntime is the part of github.com/oapi-codegen/runtime that
// cifeed/api.gen.go calls, on encoding/json alone, so this binary keeps no
// module outside the standard library (README.md, "Why Go, and why stdlib
// only"; api/README.md). It is the same as the runtime's default codec.
package oapiruntime

import "encoding/json"

// JSONUnmarshal decodes data into v.
func JSONUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
