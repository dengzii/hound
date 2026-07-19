package application

import (
	"fmt"
	"strings"

	"github.com/dengzii/hound/internal/domain"
)

var retrievalIntentInstructions = map[domain.RetrievalIntent]string{
	domain.RetrievalIntentFactoid:         "Given a fact-seeking query, retrieve passages containing the specific facts needed to answer it.",
	domain.RetrievalIntentDefinition:      "Given a term or concept, retrieve passages that define and explain it.",
	domain.RetrievalIntentHowTo:           "Given a how-to query, retrieve passages that provide actionable steps or procedures.",
	domain.RetrievalIntentTroubleshooting: "Given a troubleshooting query, retrieve passages that identify likely causes and solutions.",
	domain.RetrievalIntentComparison:      "Given a comparison query, retrieve passages containing comparable facts about the subjects.",
	domain.RetrievalIntentConceptual:      "Given a conceptual query, retrieve explanatory passages covering the underlying ideas.",
	domain.RetrievalIntentReference:       "Given a reference query, retrieve authoritative passages relevant to the topic.",
	domain.RetrievalIntentNavigational:    "Given a navigational query, retrieve passages about the named entity or destination.",
	domain.RetrievalIntentSummarization:   "Given a summarization query, retrieve passages covering the main aspects of the topic.",
}

func resolveQueryInstruction(intent domain.RetrievalIntent, explicit string) (string, error) {
	intent = domain.RetrievalIntent(strings.TrimSpace(string(intent)))
	explicit = strings.TrimSpace(explicit)
	if intent == "" {
		return explicit, nil
	}
	if !domain.IsValidRetrievalIntent(intent) {
		return "", fmt.Errorf("%w: unsupported retrieval intent %q", domain.ErrInvalidArgument, intent)
	}
	if explicit != "" {
		return explicit, nil
	}
	return retrievalIntentInstructions[intent], nil
}
