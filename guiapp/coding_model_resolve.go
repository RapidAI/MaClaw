package guiapp

import "strings"

// CodingModelSlot is one role at one layer. Set is true only when both
// sides are nonempty. ByName means Provider is an MCP display name rather
// than a stable provider id.
type CodingModelSlot struct {
	Provider string
	Model    string
	Set      bool
	ByName   bool
}

// CodingModelLayer is one place a programming agent can pin a model.
// Names are "round", "task", and "assignment", nearest first.
type CodingModelLayer struct {
	Name   string
	Review CodingModelSlot
	Coding CodingModelSlot
}

// CodingModelChoice is the pair a role will call. Follows is true when the
// coding role is using that layer's review because its coding slot is empty.
type CodingModelChoice struct {
	Provider string
	Model    string
	Layer    string
	Follows  bool
	ByName   bool
	// Distinct is true only when both roles resolve to set, different pairs.
	// A follow choice, a missing slot, or an identical pair stays false so a
	// review entry can never claim independence it does not have.
	Distinct bool
}

const (
	codingModelRoleReview      = "review"
	codingModelRoleCoding      = "coding"
	codingModelLayerRound      = "round"
	codingModelLayerTask       = "task"
	codingModelLayerAssignment = "assignment"
)

func codingModelSlot(provider, model string, byName bool) CodingModelSlot {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	set := provider != "" && model != ""
	return CodingModelSlot{
		Provider: provider,
		Model:    model,
		Set:      set,
		ByName:   byName && set,
	}
}

// ResolveCodingModel picks the nearest layer that sets the role.
// role "coding" uses the coding slot. Any other role is review.
// A layer that sets only review makes coding follow that review and stops,
// so a lower coding pin does not show through. A layer that sets only coding
// leaves review to the next layer. An empty coding result still has Follows
// set, so callers can tell "following, but nothing is configured" apart from
// an explicit pair.
func ResolveCodingModel(role string, layers ...CodingModelLayer) CodingModelChoice {
	wantCoding := strings.EqualFold(strings.TrimSpace(role), codingModelRoleCoding)
	choice := resolveCodingModelSlot(wantCoding, layers)
	if choice.Follows {
		return choice
	}
	other := resolveCodingModelSlot(!wantCoding, layers)
	choice.Distinct = codingModelChoicesDistinct(choice, other)
	return choice
}

func resolveCodingModelSlot(wantCoding bool, layers []CodingModelLayer) CodingModelChoice {
	if wantCoding {
		for _, layer := range layers {
			if layer.Coding.Set {
				return CodingModelChoice{
					Provider: layer.Coding.Provider,
					Model:    layer.Coding.Model,
					Layer:    layer.Name,
					ByName:   layer.Coding.ByName,
				}
			}
			if layer.Review.Set {
				return CodingModelChoice{
					Provider: layer.Review.Provider,
					Model:    layer.Review.Model,
					Layer:    layer.Name,
					Follows:  true,
					ByName:   layer.Review.ByName,
				}
			}
		}
		return CodingModelChoice{Follows: true}
	}
	for _, layer := range layers {
		if layer.Review.Set {
			return CodingModelChoice{
				Provider: layer.Review.Provider,
				Model:    layer.Review.Model,
				Layer:    layer.Name,
				ByName:   layer.Review.ByName,
			}
		}
	}
	return CodingModelChoice{}
}

// codingModelChoicesDistinct reports whether two resolved choices name two
// different models. Empty or matching pairs are not distinct: treating an
// unknown pair as distinct would let a same-model review claim independence.
func codingModelChoicesDistinct(a, b CodingModelChoice) bool {
	if !a.DistinctCandidate() || !b.DistinctCandidate() {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(a.Provider), strings.TrimSpace(b.Provider)) &&
		strings.EqualFold(strings.TrimSpace(a.Model), strings.TrimSpace(b.Model)) {
		return false
	}
	return true
}

// DistinctCandidate reports whether the choice names a concrete pair.
func (c CodingModelChoice) DistinctCandidate() bool {
	return strings.TrimSpace(c.Provider) != "" && strings.TrimSpace(c.Model) != ""
}

// dropCodingModelChoice removes the slot that just failed to materialize.
// A coding choice that followed review drops that review. An explicit coding
// slot drops only itself, so the same layer's review can still be used.
func dropCodingModelChoice(layers []CodingModelLayer, choice CodingModelChoice, role string) []CodingModelLayer {
	wantCoding := strings.EqualFold(strings.TrimSpace(role), codingModelRoleCoding)
	out := make([]CodingModelLayer, 0, len(layers))
	for _, layer := range layers {
		if layer.Name != choice.Layer {
			out = append(out, layer)
			continue
		}
		if wantCoding && layer.Coding.Set && !choice.Follows {
			layer.Coding = CodingModelSlot{}
		} else {
			layer.Review = CodingModelSlot{}
		}
		if layer.Review.Set || layer.Coding.Set {
			out = append(out, layer)
		}
	}
	return out
}
