package application

import "context"

func (service *Service) WebSearch(context.Context, WebSearchRequest) (WebSearchResult, error) {
	return WebSearchResult{}, notImplemented("web search")
}

func (service *Service) WebFetch(context.Context, WebFetchRequest) (WebFetchResult, error) {
	return WebFetchResult{}, notImplemented("web fetch")
}

func (service *Service) AgenticSearch(context.Context, AgenticSearchRequest) (AgenticSearchResult, error) {
	return AgenticSearchResult{}, notImplemented("agentic search")
}

func (service *Service) AgenticFetch(context.Context, AgenticFetchRequest) (AgenticFetchResult, error) {
	return AgenticFetchResult{}, notImplemented("agentic fetch")
}
