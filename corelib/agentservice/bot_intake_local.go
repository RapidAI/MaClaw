package agentservice

import "context"

// LocalIntakeDecider answers an intake decision with the local model.
//
// The local model is a decision model, not a fixed classifier: it sees the
// state that is running and picks between the decisions that state allows.
// It answers in the same contract the remote decision model answers in, so
// everything downstream - the parser, the normalisation, the spec sync, the
// commitment write - is unchanged, and a sure local answer saves the remote
// call entirely.
//
// ok=false means the local model abstained. That is not a failure: the head
// is allowed to say "I do not know", and the remote decision model then
// decides exactly as it does today.
type LocalIntakeDecider interface {
	DecideIntake(ctx context.Context, p Principal, in BotIntakeInput, content string, running []BotIntakeRun) (raw string, ok bool)
}

// SetLocalIntakeDecider installs the local decision model. A nil decider
// removes it.
func (s *Service) SetLocalIntakeDecider(d LocalIntakeDecider) {
	if s == nil {
		return
	}
	s.localIntakeDecider = d
}

// intakeCall is what the classifier is asked.
type intakeCall struct {
	p         Principal
	in        BotIntakeInput
	content   string
	running   []BotIntakeRun
	skipLocal bool
	system    string
	user      string
	remote    BotIntakeClassifier
}

// classifyIntake gives the local decision model the first word.
//
// The local answer goes through the same parser as the remote one, so an
// answer the parser cannot read is treated as a miss and the remote model
// decides on the full first pass instead of degrading to the late pass.
func (s *Service) classifyIntake(ctx context.Context, c intakeCall) (string, error) {
	if s != nil && s.localIntakeDecider != nil && !c.skipLocal {
		if raw, ok := s.localIntakeDecider.DecideIntake(ctx, c.p, c.in, c.content, c.running); ok {
			if _, parsed := parseBotIntake(raw); parsed {
				return raw, nil
			}
		}
	}
	if c.remote == nil {
		return "", nil
	}
	return c.remote(ctx, c.system, c.user)
}
