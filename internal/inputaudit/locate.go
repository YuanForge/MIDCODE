package inputaudit

import (
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// Hit is a half-open range in the original text, measured in browser UTF-16
// code units. Only offsets leave this function, never extra copies of prompts.
type Hit struct {
	Start int      `json:"start"`
	End   int      `json:"end"`
	Codes []string `json:"codes"`
}

func Locate(text string, codes []string) []Hit {
	return LocateReview(text, codes, nil)
}

func LocateReview(text string, codes []string, ai *Assessment) []Hit {
	hits := []Hit{}
	if ai != nil && ai.End > ai.Start && ai.Start >= 0 && ai.End <= units(text) {
		hits = append(hits, Hit{ai.Start, ai.End, []string{ai.Code, "ai"}})
	}
	if len(codes) == 0 {
		return hits
	}
	// Only byte boundaries at the start/end of a normalized rune are queried.
	var normalized strings.Builder
	starts, ends := make([]int, len(text)+1), make([]int, len(text)+1)
	offset := 0
	for _, r := range text {
		start := offset
		offset++
		if r > 0xffff {
			offset++
		}
		mapped := fold(r)
		if mapped < 0 {
			continue
		}
		pos := normalized.Len()
		normalized.WriteRune(mapped)
		if normalized.Len() >= len(starts) {
			starts = append(starts, make([]int, utf8.UTFMax)...)
			ends = append(ends, make([]int, utf8.UTFMax)...)
		}
		starts[pos] = start
		ends[normalized.Len()] = offset
	}
	for _, rule := range rules {
		if !slices.Contains(codes, rule.code) {
			continue
		}
		for _, pair := range rule.match.FindAllStringIndex(normalized.String(), -1) {
			hits = append(hits, Hit{starts[pair[0]], ends[pair[1]], []string{rule.code}})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Start < hits[j].Start })
	merged := hits[:0]
	for _, h := range hits {
		if n := len(merged); n > 0 && merged[n-1].End > h.Start {
			prev := &merged[n-1]
			prev.End = max(prev.End, h.End)
			for _, code := range h.Codes {
				if !slices.Contains(prev.Codes, code) {
					prev.Codes = append(prev.Codes, code)
				}
			}
		} else {
			merged = append(merged, h)
		}
	}
	return merged
}
