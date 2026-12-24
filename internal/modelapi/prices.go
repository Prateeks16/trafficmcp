package modelapi

import (
	"bytes"
	_ "embed" // for prices.json
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"strings"
)

// The list prices are in a file of their own, so that it is easy to see when they
// were checked, and against which pages. A file for LoadPrices looks the same.
//
//go:embed prices.json
var listPrices []byte

// Cost is what a call costs at list prices, in US dollars. Discounts, taxes, and
// fees for tools of the server are not in it.
type Cost struct {
	Known bool
	USD   float64
	Own   bool   // the price is from the file of the user
	Why   string // it is not known, if there are tokens to pay for
}

// Prices knows the price of models by their exact name.
type Prices struct {
	models map[string]price
	date   string // when the list was checked, such as 2026-12-24
}

type priceFile struct {
	Checked string           `json:"checked"`
	Sources []string         `json:"sources"`
	Models  map[string]price `json:"models"`
}

type price struct {
	rates
	// Above has the prices of a request with more input tokens than this. They
	// count for the whole request.
	Above *struct {
		Tokens int64 `json:"tokens"`
		rates
	} `json:"above"`
	// Tiers has what "fast" and other ways to process a request do to a price.
	Tiers map[string]float64 `json:"tiers"`
	Also  []string           `json:"also"` // other names of the same model
	own   bool               // from the file of the user
}

// rates are in US dollars for a million tokens. nil means that there is no price
// for this kind of token.
type rates struct {
	Input          *float64 `json:"input"`
	Output         *float64 `json:"output"`
	CacheRead      *float64 `json:"cache_read"`
	CacheWrite     *float64 `json:"cache_write"`
	CacheWriteLong *float64 `json:"cache_write_long"`
}

// NewPrices returns the prices that come with trafficmcp.
func NewPrices() *Prices {
	p := &Prices{models: make(map[string]price)}
	if err := p.add(listPrices, false); err != nil {
		panic(err) // a mistake in prices.json, which a test finds
	}
	return p
}

// LoadPrices returns the prices that come with trafficmcp, and adds or replaces
// those in a file.
func LoadPrices(path string) (*Prices, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	p := NewPrices()
	if err := p.add(data, true); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// Date says when the prices that come with trafficmcp were checked.
func (p *Prices) Date() string { return p.date }

func (p *Prices) add(data []byte, own bool) error {
	var file priceFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields() // a typo must not lead to a wrong price
	if err := decoder.Decode(&file); err != nil {
		return err
	}
	if len(file.Models) == 0 {
		return errors.New(`it has no "models"`)
	}
	if p.date == "" {
		p.date = file.Checked
	}
	for name, price := range file.Models {
		if err := price.check(); err != nil {
			return fmt.Errorf("model %q: %w", name, err)
		}
		// Without this, a new price would still have the other names of the old one.
		for _, old := range p.models[name].Also {
			delete(p.models, old)
		}
		price.own = own
		p.models[name] = price
	}
	// After the names themselves, so that these cannot replace a model.
	for _, price := range maps.Clone(p.models) {
		for _, name := range price.Also {
			if _, ok := p.models[name]; !ok {
				p.models[name] = price
			}
		}
	}
	return nil
}

func (p price) check() error {
	all := []rates{p.rates}
	if p.Above != nil {
		all = append(all, p.Above.rates)
		if p.Above.Tokens <= 0 {
			return errors.New(`"above" needs "tokens"`)
		}
	}
	for _, r := range all {
		if r.Input == nil || r.Output == nil {
			return errors.New(`it needs "input" and "output", in dollars for a million tokens`)
		}
		for _, rate := range []*float64{r.Input, r.Output, r.CacheRead, r.CacheWrite, r.CacheWriteLong} {
			if rate != nil && *rate < 0 {
				return errors.New("a price is below 0")
			}
		}
	}
	for name, factor := range p.Tiers {
		if factor < 0 {
			return fmt.Errorf("the tier %q is below 0", name)
		}
	}
	return nil
}

// dated matches what servers add to the name of a model, such as "-2026-03-05"
// or "-20251101".
var dated = regexp.MustCompile(`^-(\d{4}-\d{2}-\d{2}|\d{8})$`)

// find returns the price of a model. A program can ask for a name without a date,
// and the server answers with the version that this name stands for. Then the
// price of the name counts. A similar name is never enough: the price of another
// version can be different.
func (p *Prices) find(answered, asked string) (price, bool) {
	if found, ok := p.models[answered]; ok {
		return found, true
	}
	if rest, ok := strings.CutPrefix(answered, asked); ok && dated.MatchString(rest) {
		found, ok := p.models[asked]
		return found, ok
	}
	return price{}, false
}

// oneRegion is what Anthropic adds for a request that has to stay in the US.
const oneRegion = 1.1

func (p *Prices) cost(answered, asked string, u *Usage) Cost {
	if u == nil {
		return Cost{}
	}
	price, ok := p.find(answered, asked)
	if !ok {
		return Cost{Why: "no list price for this model"}
	}
	factor, ok := price.factor(u)
	if !ok {
		return Cost{Why: fmt.Sprintf("no list price for this model with the service tier %q", u.tier)}
	}
	if u.onlyInOneRegion {
		factor *= oneRegion
	}
	r := price.rates
	if price.Above != nil && u.Input > price.Above.Tokens {
		r = price.Above.rates
	}
	total, ok := r.sum(u)
	if !ok {
		return Cost{Why: "no list price for the cached tokens of this model"}
	}
	return Cost{Known: true, USD: total * factor, Own: price.own}
}

func (p price) factor(u *Usage) (float64, bool) {
	switch u.tier {
	case "", "auto", "default", "standard":
		return 1, true
	}
	factor, ok := p.Tiers[u.tier]
	if !ok && u.tier == "priority" && u.isOpenAI { // its old name
		factor, ok = p.Tiers["fast"]
	}
	return factor, ok
}

// sum returns false if there are tokens without a price.
func (r rates) sum(u *Usage) (float64, bool) {
	total := 0.0
	for _, kind := range []struct {
		tokens int64
		rate   *float64
	}{
		{u.Input - u.CacheRead - u.CacheWrite, r.Input},
		{u.CacheRead, r.CacheRead},
		{u.CacheWrite - u.CacheWriteLong, r.CacheWrite},
		{u.CacheWriteLong, r.CacheWriteLong},
		{u.Output, r.Output},
	} {
		if kind.tokens <= 0 { // a server can also contradict itself
			continue
		}
		if kind.rate == nil {
			return 0, false
		}
		total += float64(kind.tokens) * *kind.rate / 1e6
	}
	return total, true
}
