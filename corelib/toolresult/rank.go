package toolresult

import (
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	bm25K1 = 1.2
	bm25B  = 0.75
	rrfK   = 60.0
)

// RankedHit identifies a ranked document/chunk index with fused score and
// which queries matched it.
type RankedHit struct {
	Index          int
	Score          float64
	MatchedQueries []string
	ExactMatch     bool
}

type docStats struct {
	tf      map[string]int
	grams   map[string]struct{}
	length  int
	lower   string
	heading string
}

// RankTexts ranks texts (with optional parallel headings) against one or more
// queries using a hybrid BM25 + ASCII trigram + CJK 2/3-gram scorer and merges
// multiple queries with Reciprocal Rank Fusion (RRF).
//
// Designed to be reusable across both toolresult search and session journal
// prompt-match recall.
func RankTexts(texts, headings, queries []string, maxResults int) []RankedHit {
	if len(texts) == 0 || len(queries) == 0 {
		return nil
	}
	cleanQueries := normalizeQueries(queries)
	if len(cleanQueries) == 0 {
		return nil
	}
	if maxResults <= 0 {
		maxResults = defaultSearchMaxMatches
	}

	docs := make([]docStats, len(texts))
	df := make(map[string]int, 256)
	totalLen := 0
	for i, text := range texts {
		heading := ""
		if i < len(headings) {
			heading = headings[i]
		}
		tf, grams, docLen := indexText(text, heading)
		docs[i] = docStats{
			tf:      tf,
			grams:   grams,
			length:  docLen,
			lower:   strings.ToLower(text),
			heading: strings.ToLower(heading),
		}
		totalLen += docLen
		for tok := range tf {
			df[tok]++
		}
	}
	avgDL := 1.0
	if len(docs) > 0 && totalLen > 0 {
		avgDL = float64(totalLen) / float64(len(docs))
	}

	fused := make(map[int]*RankedHit)
	for _, q := range cleanQueries {
		qHits := scoreSingleQuery(docs, df, avgDL, q)
		for rank, h := range qHits {
			rrf := 1.0 / (rrfK + float64(rank+1))
			if h.exact {
				rrf += 0.25
			}
			entry, ok := fused[h.idx]
			if !ok {
				entry = &RankedHit{Index: h.idx}
				fused[h.idx] = entry
			}
			entry.Score += rrf
			entry.ExactMatch = entry.ExactMatch || h.exact
			if !containsString(entry.MatchedQueries, q) {
				entry.MatchedQueries = append(entry.MatchedQueries, q)
			}
		}
	}

	if len(fused) == 0 {
		return nil
	}
	out := make([]RankedHit, 0, len(fused))
	for _, h := range fused {
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ExactMatch != out[j].ExactMatch {
			return out[i].ExactMatch
		}
		if len(out[i].MatchedQueries) != len(out[j].MatchedQueries) {
			return len(out[i].MatchedQueries) > len(out[j].MatchedQueries)
		}
		if math.Abs(out[i].Score-out[j].Score) > 1e-12 {
			return out[i].Score > out[j].Score
		}
		return out[i].Index < out[j].Index
	})
	if len(out) > maxResults {
		out = out[:maxResults]
	}
	return out
}

type singleQueryHit struct {
	idx   int
	tier  int // 3=exact, 2=all terms (AND), 1=partial terms (OR), 0=trigram fallback
	cov   float64
	score float64
	exact bool
}

func scoreSingleQuery(docs []docStats, df map[string]int, avgDL float64, query string) []singleQueryHit {
	qLower := strings.ToLower(strings.TrimSpace(query))
	if qLower == "" {
		return nil
	}
	terms, grams := queryTermsAndGrams(qLower)
	if len(terms) == 0 && len(grams) == 0 {
		return nil
	}
	numDocs := float64(len(docs))

	hits := make([]singleQueryHit, 0, 16)
	for i, d := range docs {
		exact := strings.Contains(d.lower, qLower) || (d.heading != "" && strings.Contains(d.heading, qLower))
		matchedTerms := 0
		bm25 := 0.0
		for _, term := range terms {
			tf := d.tf[term]
			if tf == 0 {
				continue
			}
			matchedTerms++
			docFreq := df[term]
			idf := math.Log(1.0 + (numDocs-float64(docFreq)+0.5)/(float64(docFreq)+0.5))
			norm := float64(tf) + bm25K1*(1.0-bm25B+bm25B*(float64(d.length)/avgDL))
			bm25 += idf * (float64(tf) * (bm25K1 + 1.0)) / norm
		}

		gramHits := 0
		if len(grams) > 0 {
			for _, g := range grams {
				if _, ok := d.grams[g]; ok {
					gramHits++
				}
			}
		}

		if !exact && matchedTerms == 0 && gramHits == 0 {
			continue
		}

		tier := 0
		cov := 0.0
		switch {
		case exact:
			tier = 3
			cov = 1.0
		case len(terms) > 0 && matchedTerms == len(terms):
			tier = 2
			cov = 1.0
		case matchedTerms > 0:
			tier = 1
			cov = float64(matchedTerms) / float64(len(terms))
		default:
			if len(grams) > 0 {
				cov = float64(gramHits) / float64(len(grams))
			}
			// Require a meaningful fuzzy overlap so random noise doesn't pass.
			if cov < 0.34 {
				continue
			}
			tier = 0
		}

		score := bm25 + cov*2.0
		if exact {
			score += 10.0
		}
		hits = append(hits, singleQueryHit{
			idx:   i,
			tier:  tier,
			cov:   cov,
			score: score,
			exact: exact,
		})
	}
	if len(hits) == 0 {
		return nil
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].tier != hits[j].tier {
			return hits[i].tier > hits[j].tier
		}
		if math.Abs(hits[i].cov-hits[j].cov) > 1e-9 {
			return hits[i].cov > hits[j].cov
		}
		if math.Abs(hits[i].score-hits[j].score) > 1e-9 {
			return hits[i].score > hits[j].score
		}
		return hits[i].idx < hits[j].idx
	})
	return hits
}

func indexText(text, heading string) (tf map[string]int, grams map[string]struct{}, length int) {
	tf = make(map[string]int, 64)
	grams = make(map[string]struct{}, 128)
	add := func(s string, weight int) {
		tokens, gset := tokenizeHybrid(s)
		for _, tok := range tokens {
			tf[tok] += weight
			length += weight
		}
		for g := range gset {
			grams[g] = struct{}{}
		}
	}
	add(text, 1)
	if heading != "" {
		// Mild boost for matches inside Markdown heading paths.
		add(heading, 2)
	}
	return tf, grams, length
}

func queryTermsAndGrams(qLower string) (terms []string, grams []string) {
	toks, gset := tokenizeHybrid(qLower)
	seen := make(map[string]struct{}, len(toks))
	for _, tok := range toks {
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		terms = append(terms, tok)
	}
	for g := range gset {
		grams = append(grams, g)
	}
	sort.Strings(grams)
	return terms, grams
}

// tokenizeHybrid extracts lexical tokens (lowercase ASCII words + camelCase /
// snake_case parts + CJK 2-grams) and a fuzzy n-gram set (ASCII 3-grams + CJK
// 2/3-grams).
func tokenizeHybrid(s string) (tokens []string, grams map[string]struct{}) {
	grams = make(map[string]struct{})
	var asciiBuf strings.Builder
	var cjkRun []rune

	flushASCII := func() {
		if asciiBuf.Len() == 0 {
			return
		}
		raw := asciiBuf.String()
		asciiBuf.Reset()
		low := strings.ToLower(raw)
		if len(low) >= 2 {
			tokens = append(tokens, low)
		}
		// Split camelCase / snake_case / hyphen / dot identifiers.
		for _, part := range splitIdentifierParts(raw) {
			if len(part) >= 2 && part != low {
				tokens = append(tokens, part)
			}
		}
		if len(low) >= 3 {
			for i := 0; i <= len(low)-3; i++ {
				grams[low[i:i+3]] = struct{}{}
			}
		}
	}

	flushCJK := func() {
		if len(cjkRun) == 0 {
			return
		}
		if len(cjkRun) == 1 {
			tok := string(cjkRun)
			tokens = append(tokens, tok)
			grams[tok] = struct{}{}
		} else {
			for i := 0; i < len(cjkRun)-1; i++ {
				bg := string(cjkRun[i : i+2])
				tokens = append(tokens, bg)
				grams[bg] = struct{}{}
			}
			for i := 0; i < len(cjkRun)-2; i++ {
				tg := string(cjkRun[i : i+3])
				grams[tg] = struct{}{}
			}
		}
		cjkRun = cjkRun[:0]
	}

	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r):
			flushASCII()
			cjkRun = append(cjkRun, r)
		case r < utf8.RuneSelf && (isASCIILetter(r) || (r >= '0' && r <= '9') || r == '_'):
			flushCJK()
			asciiBuf.WriteRune(r)
		default:
			flushASCII()
			flushCJK()
		}
	}
	flushASCII()
	flushCJK()
	return tokens, grams
}

func splitIdentifierParts(raw string) []string {
	var parts []string
	var cur strings.Builder
	prevLower := false
	flush := func() {
		if cur.Len() > 0 {
			parts = append(parts, strings.ToLower(cur.String()))
			cur.Reset()
		}
	}
	for _, r := range raw {
		if r == '_' {
			flush()
			prevLower = false
			continue
		}
		if r >= 'A' && r <= 'Z' && prevLower {
			flush()
		}
		cur.WriteRune(r)
		prevLower = r >= 'a' && r <= 'z'
	}
	flush()
	return parts
}

func isASCIILetter(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

func normalizeQueries(queries []string) []string {
	const maxQueries = 8
	seen := make(map[string]struct{}, len(queries))
	out := make([]string, 0, min(len(queries), maxQueries))
	for _, q := range queries {
		q = strings.TrimSpace(q)
		if q == "" {
			continue
		}
		key := strings.ToLower(q)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, q)
		if len(out) >= maxQueries {
			break
		}
	}
	return out
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
