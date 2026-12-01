package usage

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"unique"

	"github.com/yetone/magpie/internal/provider"
)

// MinRankTokens is the fewest output tokens a request has to write to count
// in the model speed ranking: a short reply is nearly all wait, and its
// speed and first token say little about the model. The ranking's tooltip
// says the same number.
const MinRankTokens = 100

// ModelSpeed is one model's place in the speed ranking: the median of its
// requests' output tokens a second after the first, and of the wait for the
// first token, over the requests that count. Median, so one stalled or one
// burst reply doesn't move it. Both are read off a histogram of 2% bins, so
// a median is within 1% of the exact one.
type ModelSpeed struct {
	Model string `json:"model"`
	// Tier is the recorded speed class in a tier-specific ranking.
	Tier string `json:"tier,omitempty"`
	// Requests are the requests that counted: answered, streamed and timed,
	// of MinRankTokens or more
	Requests int `json:"requests"`
	// Speed is the median tokens a second (Row.Decode's), over SpeedN
	// requests whose speed was measured; 0 for none
	Speed  float64 `json:"tps,omitempty"`
	SpeedN int     `json:"tps_n,omitempty"`
	// TTFT is the median ms to the first token, over Requests
	TTFT int64 `json:"ttft_ms,omitempty"`
}

// speedHist counts values by the 2% bin they fall in, so a chunk of
// hundreds of thousands of requests is a few hundred numbers, and a page
// adds the chunks' up instead of sorting every request's. The bins are
// kept in order, 8 bytes each: a map of them took two to three times
// that, and every chunk's part keeps one for each model it ran (#2278).
// On disk it is the JSON object a map of bin to count was.
type speedHist []histCount

type histCount struct {
	bin uint16
	n   uint32
}

// inc counts n more values in bin b.
func (h *speedHist) inc(b uint16, n uint32) {
	i, ok := slices.BinarySearchFunc(*h, b, func(c histCount, b uint16) int { return cmp.Compare(c.bin, b) })
	if ok {
		(*h)[i].n += n
		return
	}
	*h = slices.Insert(*h, i, histCount{b, n})
}

func (h speedHist) MarshalJSON() ([]byte, error) {
	out := []byte{'{'}
	for i, c := range h {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, '"')
		out = strconv.AppendUint(out, uint64(c.bin), 10)
		out = append(out, '"', ':')
		out = strconv.AppendUint(out, uint64(c.n), 10)
	}
	return append(out, '}'), nil
}

func (h *speedHist) UnmarshalJSON(b []byte) error {
	var m map[uint16]uint32
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	out := make(speedHist, 0, len(m))
	for bin, n := range m {
		out = append(out, histCount{bin, n})
	}
	slices.SortFunc(out, func(a, b histCount) int { return cmp.Compare(a.bin, b.bin) })
	*h = out
	return nil
}

const (
	histStep = 1.02
	// histZero is the bin of 1: values from ~0.0003 to ~10^8 have one
	histZero = 400
)

var histLog = math.Log(histStep)

func histBin(v float64) uint16 {
	b := math.Floor(math.Log(v)/histLog) + histZero
	return uint16(min(max(b, 0), math.MaxUint16))
}

// histValue is the middle of bin b.
func histValue(b uint16) float64 {
	return math.Exp((float64(b) - histZero + 0.5) * histLog)
}

func (h speedHist) total() (n int) {
	for _, c := range h {
		n += int(c.n)
	}
	return n
}

// median is the middle of the values counted, the mean of the two middle
// ones for an even count; 0 for none.
func (h speedHist) median() float64 {
	n := h.total()
	if n == 0 {
		return 0
	}
	lo, hi := (n-1)/2, n/2
	var got, seen int
	var sum float64
	for _, c := range h {
		next := seen + int(c.n)
		if lo >= seen && lo < next {
			sum += histValue(c.bin)
			got++
		}
		if hi >= seen && hi < next {
			sum += histValue(c.bin)
			got++
		}
		seen = next
	}
	return sum / float64(got)
}

// Rates are the speeds a Totals' replies wrote at, each its own, in
// histograms of 2% bins: Speed the measured ones' (Row.Decode), Floor the
// floors of those read from session files (Row.Floor). A sum's speed is
// their median, as a ranking's is (ModelSpeed), so it is the figure most
// of its rows show: tokens over summed time let a few replies held for
// minutes before their first token outweigh hundreds that streamed. A
// Rates is never changed once made, only replaced: a Totals is copied by
// value, and the copies share it.
type Rates struct {
	Speed speedHist `json:"s,omitempty"`
	Floor speedHist `json:"f,omitempty"`
}

// rateBin is the bin of n tokens over ms.
func rateBin(n int, ms int64) uint16 { return histBin(float64(n) * 1000 / float64(ms)) }

// plus is r and o counted together, a new Rates when both have any.
func (r *Rates) plus(o *Rates) *Rates {
	switch {
	case o == nil:
		return r
	case r == nil:
		return o
	}
	return &Rates{Speed: r.Speed.plus(o.Speed), Floor: r.Floor.plus(o.Floor)}
}

// withSpeed is r with one more measured speed, n tokens over ms.
func (r *Rates) withSpeed(n int, ms int64) *Rates {
	return r.plus(&Rates{Speed: speedHist{{rateBin(n, ms), 1}}})
}

// withFloor is r with one more floor, n tokens over ms.
func (r *Rates) withFloor(n int, ms int64) *Rates {
	return r.plus(&Rates{Floor: speedHist{{rateBin(n, ms), 1}}})
}

// ProviderSpeed is one model's place on one provider: its speed as
// ModelSpeed's, over that provider's requests, and how its tries there
// went. Facts only: a failed try may be the agent's request as much as
// the provider, and a reply naming another model may be a name the
// provider's list doesn't give.
type ProviderSpeed struct {
	ModelSpeed
	Provider string `json:"provider"`
	// Tries are the tries sent to the provider for the model, not
	// rejected before sending, a probe or canceled by the agent
	Tries int `json:"tries"`
	// Failed are those of Tries that failed, handed on to another
	// provider or not (Row.Failed, Row.HandedOn)
	Failed int `json:"failed,omitempty"`
	// Swapped are those of Tries whose reply named another model than
	// the one asked for (Row.Swapped)
	Swapped int `json:"swapped,omitempty"`
}

// modelHist is what one model's counted requests measured on one
// provider, and how its tries there went.
type modelHist struct {
	Requests int       `json:"n"`
	Speed    speedHist `json:"s,omitempty"`
	TTFT     speedHist `json:"t,omitempty"`
	Tries    int       `json:"r,omitempty"`
	Failed   int       `json:"f,omitempty"`
	Swapped  int       `json:"w,omitempty"`
}

// speedRank keeps one histogram per model, provider and speed tier.
// A page merges the histograms of the chunks it reads.
type speedRank map[string]*modelHist

func (p *RequestPage) setSpeedRanks(s speedRank) {
	p.Speeds, p.ProviderSpeeds = s.result(false)
	p.SpeedsByTier, p.ProviderSpeedsByTier = s.result(true)
}

func rankKey(model, provider, tier string) string { return model + "\x00" + provider + "\x00" + tier }

func rankOf(k string) (model, provider, tier string) {
	model, rest, _ := strings.Cut(k, "\x00")
	provider, tier, _ = strings.Cut(rest, "\x00")
	return model, provider, tier
}

func rankedSpeedTier(r *Row) string {
	served := strings.ToLower(strings.TrimSpace(r.TierServed))
	sent := strings.ToLower(strings.TrimSpace(r.TierSent))
	host, _, _ := strings.Cut(r.Host, " as ")
	// The ChatGPT backend can echo default on an accelerated call.
	// Anthropic's service_tier is capacity; speed is what Magpie sent.
	if served == "auto" || served == "default" && host == provider.HostOf(provider.CodexBase) ||
		(served == "standard" || served == "priority") && host == "api.anthropic.com" {
		served = ""
	}
	switch cmp.Or(served, sent) {
	case "standard", "default":
		return "standard"
	case "priority", "fast":
		return "fast"
	case "ultrafast":
		return "ultrafast"
	case "":
		if r.Source != "log" && r.Source != SourceReported {
			switch strings.ToLower(strings.TrimSpace(r.TierAsked)) {
			case "", "default", "standard", "auto":
				return "standard"
			}
		}
	}
	return "other"
}

func (s speedRank) of(key string) *modelHist {
	m := s[key]
	if m == nil {
		m = &modelHist{}
		// unique's copy, so a chunk's part holds none of the chunk's strings
		s[unique.Make(key).Value()] = m
	}
	return m
}

// add counts r's try on its provider, when it is not rejected or canceled;
// and its speed when it is fair to rank by: not a try handed on to
// another, not failed, its first token timed, and it wrote MinRankTokens
// or more.
func (s speedRank) add(r *Row) {
	if r.IsRejected() || r.Canceled() {
		return
	}
	m := s.of(rankKey(r.Model, r.Provider, rankedSpeedTier(r)))
	m.Tries++
	switch {
	case r.HandedOn || r.Failed():
		m.Failed++
		return
	case r.Swapped:
		m.Swapped++
	}
	if r.TTFT <= 0 || r.Output < MinRankTokens {
		return
	}
	m.Requests++
	m.TTFT.inc(histBin(float64(r.TTFT)), 1)
	if n, w := r.Decode(); w > 0 && n >= MinRankTokens {
		m.Speed.inc(histBin(float64(n)*1000/float64(w)), 1)
	}
}

// merge adds o's counts to s's.
func (s speedRank) merge(o speedRank) {
	for k, x := range o {
		s.of(k).merge(x)
	}
}

func (m *modelHist) merge(x *modelHist) {
	m.Requests += x.Requests
	m.Tries += x.Tries
	m.Failed += x.Failed
	m.Swapped += x.Swapped
	m.Speed = m.Speed.plus(x.Speed)
	m.TTFT = m.TTFT.plus(x.TTFT)
}

// plus is h with o's counts added, both in order, merged in one pass.
func (h speedHist) plus(o speedHist) speedHist {
	switch {
	case len(o) == 0:
		return h
	case len(h) == 0:
		return slices.Clone(o)
	}
	out := make(speedHist, 0, len(h)+len(o))
	i, j := 0, 0
	for i < len(h) && j < len(o) {
		switch a, b := h[i], o[j]; {
		case a.bin < b.bin:
			out = append(out, a)
			i++
		case a.bin > b.bin:
			out = append(out, b)
			j++
		default:
			out = append(out, histCount{a.bin, a.n + b.n})
			i++
			j++
		}
	}
	out = append(append(out, h[i:]...), o[j:]...)
	return slices.Clip(out)
}

// clip lets go of the room s's histograms grew into: a chunk's part
// keeps them for as long as the chunk is read.
func (s speedRank) clip() {
	for _, m := range s {
		m.Speed, m.TTFT = slices.Clip(m.Speed), slices.Clip(m.TTFT)
	}
}

func (m *modelHist) speedOf(model, tier string) ModelSpeed {
	return ModelSpeed{
		Model: model, Tier: tier, Requests: m.Requests, SpeedN: m.Speed.total(),
		TTFT: int64(m.TTFT.median() + 0.5), Speed: m.Speed.median(),
	}
}

// result ranks the models and their providers. In combined mode it merges
// sample histograms across tiers before calculating any median.
func (s speedRank) result(byTier bool) ([]ModelSpeed, []ProviderSpeed) {
	providers := s
	if !byTier {
		providers = make(speedRank, len(s))
		for k, m := range s {
			model, prov, _ := rankOf(k)
			providers.of(rankKey(model, prov, "")).merge(m)
		}
	}
	byModel := speedRank{}
	var perProvider []ProviderSpeed
	for k, x := range providers {
		model, prov, tier := rankOf(k)
		// A provider that was tried and had no sample still has try
		// counts in the combined view.
		if !byTier || x.Requests > 0 {
			perProvider = append(perProvider, ProviderSpeed{ModelSpeed: x.speedOf(model, tier), Provider: prov, Tries: x.Tries, Failed: x.Failed, Swapped: x.Swapped})
		}
		if x.Requests == 0 {
			continue
		}
		byModel.of(rankKey(model, "", tier)).merge(x)
	}
	out := make([]ModelSpeed, 0, len(byModel))
	for k, m := range byModel {
		model, _, tier := rankOf(k)
		out = append(out, m.speedOf(model, tier))
	}
	slices.SortFunc(out, func(a, b ModelSpeed) int {
		return cmp.Or(fasterFirst(a, b), strings.Compare(a.Tier, b.Tier))
	})
	place := make(map[[2]string]int, len(out))
	for i, m := range out {
		place[[2]string{m.Model, m.Tier}] = i + 1
	}
	slices.SortFunc(perProvider, func(a, b ProviderSpeed) int {
		pa, pb := place[[2]string{a.Model, a.Tier}], place[[2]string{b.Model, b.Tier}]
		switch {
		case pa != pb:
			// models without a counted request last
			if pa == 0 || pb != 0 && pa > pb {
				return 1
			}
			return -1
		case a.Model != b.Model:
			return strings.Compare(a.Model, b.Model)
		}
		if c := fasterFirst(a.ModelSpeed, b.ModelSpeed); c != 0 {
			return c
		}
		if a.Tries != b.Tries {
			return b.Tries - a.Tries
		}
		return strings.Compare(a.Provider, b.Provider)
	})
	return out, perProvider
}

// fasterFirst orders a ranking: the fastest first, then the one with
// more requests, then by name.
func fasterFirst(a, b ModelSpeed) int {
	switch {
	case a.Speed != b.Speed:
		if a.Speed > b.Speed {
			return -1
		}
		return 1
	case a.Requests != b.Requests:
		return b.Requests - a.Requests
	}
	return strings.Compare(a.Model, b.Model)
}
