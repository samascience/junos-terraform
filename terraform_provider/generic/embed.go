package generic

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"sync"

	"terraform_provider/patch"
)

var (
	schemaOnce sync.Once
	schema     *patch.Schema
	schemaErr  error
)

// LoadSchema returns the embedded schema: a compiled model, the pyang JSON
// (trimmed or full), or a family catalog's offline union. All formats may be
// raw or gzipped. Safe to call from multiple goroutines; it is read once.
func LoadSchema(raw []byte) (*patch.Schema, error) {
	schemaOnce.Do(func() {
		var model compiledModel
		model, schemaErr = decodeModel(raw)
		schema = model.compiled
	})
	return schema, schemaErr
}

// decodeModel does not cache: each server factory owns its immutable model.
func decodeModel(data []byte) (compiledModel, error) {
	if bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		r, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return compiledModel{}, fmt.Errorf("decompress schema: %w", err)
		}
		defer func() { _ = r.Close() }()
		data, err = io.ReadAll(r)
		if err != nil {
			return compiledModel{}, fmt.Errorf("read decompressed schema: %w", err)
		}
	}
	if patch.IsFamilyCatalog(data) {
		c, err := patch.UnmarshalFamilyCatalog(data)
		if err != nil {
			return compiledModel{}, err
		}
		return compiledModel{compiled: c.UnionSchema(), catalog: c, fingerprint: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
	}
	if patch.IsCompiledSchema(data) {
		s, err := patch.UnmarshalSchema(data)
		return compiledModel{compiled: s}, err
	}
	var w patch.TrimmedSchemaWrapper
	if err := json.Unmarshal(data, &w); err != nil {
		return compiledModel{}, fmt.Errorf("unmarshal schema JSON: %w", err)
	}
	if len(w.Root.Children) == 0 {
		return compiledModel{}, fmt.Errorf("schema JSON has no root children")
	}
	return compiledModel{compiled: patch.CompileSchema(w.Root.Children)}, nil
}

// ResetSchema allows tests to re-run LoadSchema with different data.
func ResetSchema() {
	schemaOnce = sync.Once{}
	schema = nil
	schemaErr = nil
}
