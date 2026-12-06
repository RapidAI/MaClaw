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
	if strings.EqualFold(strings.TrimSpace(role), codingModelRoleCoding) {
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
