package memory

// BigramOverlap compares two texts with the same character-bigram view that
// Similar and Restated use and returns the number of shared bigrams together
// with the overlap coefficient shared / min(|bigrams(a)|, |bigrams(b)|).
//
// The coefficient answers "how much of the shorter text shows up in the longer
// one". That is what citation alignment needs: a reply is usually much longer
// than the memory it leans on, and Jaccard would dilute the match with the
// reply's extra words. It returns zero when either text has no bigrams.
func BigramOverlap(a, b string) (int, float64) {
	x, y := bigrams(Normalize(a)), bigrams(Normalize(b))
	if len(x) == 0 || len(y) == 0 {
		return 0, 0
	}
	shared := 0
	for k := range x {
		if _, ok := y[k]; ok {
			shared++
		}
	}
	shorter := len(x)
	if len(y) < shorter {
		shorter = len(y)
	}
	return shared, float64(shared) / float64(shorter)
}
