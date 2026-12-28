package agent

// Ask is a question that holds a run until a person answers it.
type Ask struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"` // select, confirm, input or editor.
	Title       string   `json:"title"`
	Message     string   `json:"message,omitempty"`
	Options     []string `json:"options,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Text        string   `json:"text,omitempty"` // What an editor starts with.
}

type Answer struct {
	ID        string `json:"id"`
	Value     string `json:"value"`
	Confirmed bool   `json:"confirmed"`
	Cancelled bool   `json:"cancelled"`
}

// Answerer is a Job whose agent can ask. Answer reports false once it is over.
type Answerer interface{ Answer(Answer) bool }
