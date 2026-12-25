//go:build !tokenkit_rust || !cgo

package tokenkit

func countOpenAI(text string, cl100k bool) int {
	return countGo(text, cl100k)
}

func estimateText(text string, w *weights) float64 {
	return estimateGo(text, w)
}
