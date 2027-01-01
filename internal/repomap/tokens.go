package repomap

// EstimateTokens approximates the token count of s: 4 ASCII characters ≈ 1
// token, every non-ASCII rune ≈ 1 token. The estimate is deterministic and
// deliberately conservative for code.
func EstimateTokens(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < 128 {
			ascii++
		} else {
			other++
		}
	}
	return (ascii+3)/4 + other
}
