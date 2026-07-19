package ports

import "context"

type AgentMessage struct {
	Role    string
	Content string
}

type AgentToolDefinition struct {
	Name        string
	Description string
	InputSchema map[string]any
}

type AgentCompletionRequest struct {
	Messages []AgentMessage
	Tools    []AgentToolDefinition
	Model    string
}

type AgentToolCall struct {
	ID        string
	Name      string
	Arguments map[string]any
}

type AgentCompletion struct {
	Content   string
	ToolCalls []AgentToolCall
}

type AgentModel interface {
	Complete(context.Context, AgentCompletionRequest) (AgentCompletion, error)
}
