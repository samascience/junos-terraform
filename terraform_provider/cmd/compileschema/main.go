// Command compileschema compiles a schema, as JSON from the pyang plugin
// (raw or gzipped), into a patch.Schema's binary form (gzipped), which the
// generic provider embeds so that it does not parse the JSON each time it
// starts.
//
//	go run ./cmd/compileschema trimmed_schema.json.gz schema.bin.gz
package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"terraform_provider/patch"
)

func main() {
	var err error
	switch {
	case len(os.Args) >= 2 && os.Args[1] == "family":
		err = familyCommand(os.Args[2:])
	case len(os.Args) >= 2 && os.Args[1] == "export":
		err = exportCommand(os.Args[2:])
	case len(os.Args) == 3:
		err = run(os.Args[1], os.Args[2])
	default:
		fmt.Fprintln(os.Stderr, "usage: compileschema SCHEMA.json[.gz] OUT.bin.gz")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "compileschema:", err)
		os.Exit(1)
	}
}

func run(in, out string) error {
	s, err := readModel(in)
	if err != nil {
		return err
	}
	compiled, err := s.MarshalBinary()
	if err != nil {
		return err
	}
	return writeArtifact(out, compiled, true)
}

func readArtifact(in string) ([]byte, error) {
	data, err := os.ReadFile(in)
	if err != nil {
		return nil, err
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		r, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		defer func() { _ = r.Close() }()
		return io.ReadAll(r)
	}
	return data, nil
}

func readModel(in string) (*patch.Schema, error) {
	data, err := readArtifact(in)
	if err != nil {
		return nil, err
	}
	var w patch.TrimmedSchemaWrapper
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("%s: %w", in, err)
	}
	if len(w.Root.Children) == 0 {
		return nil, fmt.Errorf("%s: no root children", in)
	}
	return patch.CompileSchema(w.Root.Children), nil
}

func writeArtifact(out string, data []byte, compress bool) error {
	if !compress {
		return atomicWrite(out, data)
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := zw.Write(data); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return atomicWrite(out, buf.Bytes())
}
