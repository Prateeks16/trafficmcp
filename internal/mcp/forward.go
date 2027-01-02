package mcp

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// NewForwarder returns a server that passes every call on to the trafficmcp
// that runs at endpoint, such as "http://127.0.0.1:8889/mcp". An agent that can
// only start programs talks to this server over stdio, and so sees the same
// traffic as everyone else who uses the running proxy.
//
// It copies the list of tools from the running server. So it needs no knowledge
// of the tools, and fits even if the running trafficmcp is another version.
func NewForwarder(ctx context.Context, endpoint string) (*mcp.Server, error) {
	session, err := connect(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	defer session.Close()

	remote := session.InitializeResult()
	if remote.ServerInfo == nil || remote.ServerInfo.Name != serverName {
		return nil, fmt.Errorf("the MCP server at %s is not trafficmcp", endpoint)
	}
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("list the tools of %s: %w", endpoint, err)
	}

	server := mcp.NewServer(remote.ServerInfo, &mcp.ServerOptions{Instructions: remote.Instructions})
	for _, tool := range list.Tools {
		// This AddTool is the simple one. It does not check arguments or
		// results, and the running server does that anyway.
		server.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return forward(ctx, endpoint, req.Params)
		})
	}
	return server, nil
}

// forward makes one call. It opens a new session each time, which takes a few
// milliseconds on the same machine. A session that stays open would be dead for
// good after the proxy has been restarted.
func forward(ctx context.Context, endpoint string, params *mcp.CallToolParamsRaw) (*mcp.CallToolResult, error) {
	session, err := connect(ctx, endpoint)
	if err != nil {
		// As the result and not as an error, so that the agent gets to read it.
		result := textResult(fmt.Sprintf("The trafficmcp proxy is not running any more. Start it again with \"trafficmcp start\". (%v)", err))
		result.IsError = true
		return result, nil
	}
	defer session.Close()
	return session.CallTool(ctx, &mcp.CallToolParams{Name: params.Name, Arguments: params.Arguments})
}

func connect(ctx context.Context, endpoint string) (*mcp.ClientSession, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: serverName + "-forwarder", Version: Version}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             endpoint,
		DisableStandaloneSSE: true, // the server never sends anything on its own
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", endpoint, err)
	}
	return session, nil
}
