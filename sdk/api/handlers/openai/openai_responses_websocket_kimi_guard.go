package openai

import (
	"github.com/router-for-me/CLIProxyAPI/v8/internal/interfaces"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/api/handlers"
)

const kimiGuardWSBodyPrefix = `{"error":{"message":"Kimi fallback cannot safely preserve this agent-message context. Use a compatible provider or a new verified plain-text task.","type":"invalid_request_error","code":"kimi_agent_context_not_supported","param":"input"`
const kimiGuardWSBody = kimiGuardWSBodyPrefix + `}}`

func kimiGuardWebsocketDirectErrorBody(msg *interfaces.ErrorMessage) []byte {
	return handlers.KimiGuardNativeDirectErrorBody(msg)
}
