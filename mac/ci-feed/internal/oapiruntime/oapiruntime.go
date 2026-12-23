// Package oapiruntime is the part of github.com/oapi-codegen/runtime that
// api.gen.go calls, on encoding/json alone, so the server needs no module
// outside the standard library (api/README.md). It is the same as the
// runtime's default codec.
package oapiruntime

import (
	"encoding/json"
	"io"
)

// JSONMarshalWrite encodes v to w in one write.
func JSONMarshalWrite(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}
