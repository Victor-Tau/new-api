//go:build ignore

// Export binary data for Rust from the same codec and Unicode tables as Go.
// No downloaded vocabulary, parsing of Go source, or runtime file I/O.
package main

import (
	"log"
	"os"
	"path/filepath"
	"unicode"

	"github.com/QuantumNous/new-api/tokenkit/internal/feature"
	"github.com/tiktoken-go/tokenizer/codec"
)

func main() {
	vocabulary("o200k", codec.NewO200kBase(), 199998)
	vocabulary("cl100k", codec.NewCl100kBase(), 100256)

	// Each byte is a Unicode category used by the two pre-tokenizers.
	classes := make([]byte, unicode.MaxRune+1)
	features := make([]byte, len(classes))
	for r := rune(0); r <= unicode.MaxRune; r++ {
		// The high bit marks runs of identical features that count once.
		kind := feature.Of(r)
		features[r] = byte(kind)
		if kind.Groups() {
			features[r] |= 0x80
		}

		switch {
		case unicode.In(r, unicode.Lu, unicode.Lt):
			classes[r] = 'U'
		case unicode.Is(unicode.Ll, r):
			classes[r] = 'L'
		case unicode.In(r, unicode.Lo, unicode.Lm):
			classes[r] = 'O'
		case unicode.IsMark(r):
			classes[r] = 'M'
		case unicode.IsNumber(r):
			classes[r] = 'N'
		case unicode.IsSpace(r):
			classes[r] = 'S'
		}
	}
	write("classes", classes)
	write("features", features)
}

// The rank is the record number. Decode one ID at a time because BPE tokens
// can contain arbitrary bytes, including partial UTF-8 characters and NUL.
func vocabulary(name string, c *codec.Codec, size uint) {
	var data []byte
	for rank := range size {
		token, err := c.Decode([]uint{rank})
		if err != nil || len(token) == 0 || len(token) > 255 {
			log.Fatalf("%s rank %d, length %d: %v", name, rank, len(token), err)
		}
		data = append(data, byte(len(token)))
		data = append(data, token...)
	}
	if _, err := c.Decode([]uint{size}); err == nil {
		log.Fatalf("%s has more than %d tokens", name, size)
	}
	write(name, data)
}

func write(name string, data []byte) {
	if err := os.WriteFile(filepath.Join(os.Getenv("OUT_DIR"), name), data, 0o644); err != nil {
		log.Fatal(err)
	}
}
