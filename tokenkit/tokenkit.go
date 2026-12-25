// Package tokenkit estimates LLM token counts for text and images without
// calling an upstream API.
//
// Text is counted exactly with tiktoken for OpenAI GPT and o-series models and
// estimated with per-tokenizer weights for Claude, Gemini, and other models.
// Image costs follow each provider's published sizing rules. The weights were
// calibrated against upstream usage on real agent traffic (Claude Code and
// Codex sessions).
package tokenkit

import (
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/tokenkit/internal/feature"
)

// Family is a tokenizer family. Models in one family tokenize text alike.
type Family string

const (
	FamilyOpenAI   Family = "openai"    // GPT and o-series models
	FamilyClaude   Family = "claude"    // Claude models before Claude Opus 4.7
	FamilyClaude47 Family = "claude4.7" // Claude Opus 4.7 and later, including Claude 5, Fable, and Mythos
	FamilyGemini   Family = "gemini"    // Gemini models
	FamilyUnknown  Family = "unknown"   // everything else
)

// ModelFamily classifies a model name, case-insensitively. Vendor prefixes and
// date suffixes are allowed (for example us.anthropic.claude-opus-4-7-v1:0).
func ModelFamily(model string) Family {
	model = strings.ToLower(model)
	switch {
	case strings.Contains(model, "gemini"):
		return FamilyGemini
	case strings.Contains(model, "claude"):
		if claudeUsesOpus47Tokenizer(model) {
			return FamilyClaude47
		}
		return FamilyClaude
	case isOpenAITextModel(model):
		return FamilyOpenAI
	default:
		return FamilyUnknown
	}
}

func isOpenAITextModel(model string) bool {
	for _, marker := range []string{"gpt-", "o1", "o3", "o4", "chatgpt"} {
		if strings.Contains(model, marker) {
			return true
		}
	}
	return false
}

// claudeUsesOpus47Tokenizer reports whether a lower-cased Claude model name uses
// the tokenizer and high-resolution image tier introduced with Claude Opus 4.7.
// Claude 4.7 and later use them; names without a version are treated as new.
func claudeUsesOpus47Tokenizer(model string) bool {
	major, minor, ok := modelVersion(model, "claude-")
	if !ok {
		return true
	}
	return major > 4 || (major == 4 && minor >= 7)
}

// modelVersion reads the first one- or two-digit version numbers after prefix,
// skipping family names (claude-opus-4-7, claude-3-5-sonnet, gemini-3.7-flash).
// A date such as 20250929 ends the version. ok is false when no version is found.
func modelVersion(model, prefix string) (major, minor int, ok bool) {
	_, name, found := strings.Cut(model, prefix)
	if !found {
		return 0, 0, false
	}
	version := make([]int, 0, 2)
	for part := range strings.FieldsFuncSeq(name, func(r rune) bool { return r == '-' || r == '.' }) {
		digits := len(part) - len(strings.TrimLeft(part, "0123456789"))
		if digits == 0 || digits > 2 {
			if len(version) > 0 {
				break
			}
			continue
		}
		n, _ := strconv.Atoi(part[:digits])
		version = append(version, n)
		if len(version) == 2 || digits < len(part) {
			break
		}
	}
	switch len(version) {
	case 0:
		return 0, 0, false
	case 1:
		return version[0], 0, true
	default:
		return version[0], version[1], true
	}
}

// weights are the estimated tokens per text feature.
type weights [feature.Count]float64

// Word, Number, CJK, Symbol, URLDelim, Newline, and Space are calibrated
// against upstream counts on agent traffic. MathSymbol, AtSign, and Emoji make
// up under 0.3% of that traffic and keep their earlier values. FamilyUnknown
// keeps the earlier OpenAI weights; no other vendor was calibrated.
var familyWeights = map[Family]weights{
	FamilyGemini: {
		feature.Word: 0.89, feature.Number: 2.42, feature.CJK: 0.93, feature.Symbol: 0.65,
		feature.MathSymbol: 1.05, feature.URLDelim: 1.3, feature.AtSign: 2.5, feature.Emoji: 1.08,
		feature.Newline: 1.28, feature.Space: 0,
	},
	FamilyClaude: {
		feature.Word: 1.24, feature.Number: 1.53, feature.CJK: 1.38, feature.Symbol: 0.66,
		feature.MathSymbol: 4.52, feature.URLDelim: 0.74, feature.AtSign: 2.82, feature.Emoji: 2.6,
		feature.Newline: 1.19, feature.Space: 0.14,
	},
	FamilyClaude47: {
		feature.Word: 1.52, feature.Number: 1.77, feature.CJK: 1.4, feature.Symbol: 0.89,
		feature.MathSymbol: 4.52, feature.URLDelim: 1.45, feature.AtSign: 2.82, feature.Emoji: 2.6,
		feature.Newline: 1.38, feature.Space: 0.21,
	},
	FamilyOpenAI: {
		feature.Word: 0.75, feature.Number: 1.86, feature.CJK: 0.96, feature.Symbol: 0.6,
		feature.MathSymbol: 2.68, feature.URLDelim: 0.77, feature.AtSign: 2.0, feature.Emoji: 2.12,
		feature.Newline: 0.95, feature.Space: 0.17,
	},
	FamilyUnknown: {
		feature.Word: 1.02, feature.Number: 1.55, feature.CJK: 0.85, feature.Symbol: 0.4,
		feature.MathSymbol: 2.68, feature.URLDelim: 1.0, feature.AtSign: 2.0, feature.Emoji: 2.12,
		feature.Newline: 0.5, feature.Space: 0.42,
	},
}

// Estimate returns the estimated token count of text for model, using the
// weights of the model's family. It never runs a tokenizer; use Count for an
// exact count where one is available.
func Estimate(model, text string) int {
	if text == "" {
		return 0
	}
	return EstimateFamily(ModelFamily(model), text)
}

// EstimateFamily returns the estimated token count of text for a tokenizer
// family. Unrecognized families use the FamilyUnknown weights.
func EstimateFamily(family Family, text string) int {
	w, ok := familyWeights[family]
	if !ok {
		w = familyWeights[FamilyUnknown]
	}
	count := estimateText(text, &w)
	return int(math.Ceil(count))
}

func estimateGo(text string, w *weights) float64 {
	var count float64
	previous := feature.Count
	for _, r := range text {
		kind := feature.Of(r)
		if kind != previous || !kind.Groups() {
			count += w[kind]
		}
		previous = kind
	}
	return count
}
