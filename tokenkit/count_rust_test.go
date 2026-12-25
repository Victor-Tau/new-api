//go:build tokenkit_rust && cgo

package tokenkit

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRustMatchesGo(t *testing.T) {
	for _, model := range []struct {
		name   string
		cl100k bool
	}{
		{"gpt-4o", false},
		{"ft:GPT-4-0613:org:custom", true},
	} {
		t.Run(model.name, func(t *testing.T) {
			t.Parallel()
			for _, input := range []struct{ name, text string }{
				{"embedded NUL", "first\x00second\x00"},
				{"literal special tokens", "<|endoftext|><|fim_prefix|><|endofprompt|>"},
				{"tool arguments", "{\"name\":\"read_file\",\"arguments\":{\"path\":\"/代码/test.go\",\"line\":12345}}"},
				{"contractions", "I'll isn't CAN'T We'd I'VE he'ſ they're 'soup"},
				{"case and marks", "中文API XMLParser ǅʰABC Café e\u0301 \u0301Aʰ ऐं 한국어 👩🏽‍💻"},
				{"numbers", "١٢٣４５ ½⑨0001.02e+10 " + strings.Repeat("12345", 209)},
				{"indented blank lines", "a\n  \n \r\n\t\nb  \u00a0\u3000x  "},
				{"symbol suffixes", " //\r\n/\n///api\n\t---\r\n\r\n/ok"},
				{"BPE ties", "aaaaa ababababa ======== 你好你好你好"},
				{"byte cut", "prefix: " + strings.Repeat("ab", 512) + "abc xyz"},
				{"rune spanning cut", strings.Repeat("界", 342) + "中英文" + strings.Repeat("a", 1025)},
				{"long spaces and symbols", "x" + strings.Repeat(" ", 2051) + strings.Repeat("!=", 1040)},
			} {
				want := countGo(input.text, model.cl100k)
				require.Positive(t, want, input.name)
				// Test the native result directly so a fallback cannot mask a failure.
				assert.Equal(t, want, countRust(input.text, model.cl100k), input.name)
				assert.Equal(t, want, Count(model.name, input.text), input.name)
			}

			const malformed = "a\xff\xf0\x9f b"
			require.Zero(t, countRust(malformed, model.cl100k))
			assert.Equal(t, countGo(malformed, model.cl100k), Count(model.name, malformed))
			assert.Zero(t, Count(model.name, ""))
		})
	}
}

func TestRustEstimateMatchesGo(t *testing.T) {
	for family, w := range familyWeights {
		for _, text := range []string{
			strings.Repeat("x", 31), strings.Repeat("y", 32),
			strings.Repeat(" ", 100), strings.Repeat("\t\n\r\u00a0", 17),
			"abc123DE １２３½ 𝑥∑⚡🙂あいう中文한국어 https://a@b.co/q?k=42&v=1#top",
			strings.Repeat("func(a, b int) { return a+b }\n", 100),
		} {
			// Even a small difference before rounding can change the billed count.
			assert.Equal(t, estimateGo(text, &w), estimateRust(text, &w), family)
		}
		malformed := strings.Repeat("abc\xff", 10)
		require.Negative(t, estimateRust(malformed, &w))
		assert.Equal(t, estimateGo(malformed, &w), estimateText(malformed, &w))
	}
}
