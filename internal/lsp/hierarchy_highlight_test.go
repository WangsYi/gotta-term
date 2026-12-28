package lsp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

func TestClient_DocumentHighlightsAndHierarchies(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	root := t.TempDir()
	uri := PathToURI(filepath.Join(root, "main.go"))

	clientEnd, serverEnd := NewPipePair()
	srvConn := NewConn(serverEnd, RPCHandlerFuncs{
		OnRequest: func(_ context.Context, method string, params json.RawMessage) (any, error) {
			switch method {
			case "initialize":
				return InitializeResult{
					Capabilities: ServerCapabilities{
						DocumentHighlightProvider: CapabilityFlag{Enabled: true},
						CallHierarchyProvider:     CapabilityFlag{Enabled: true},
						TypeHierarchyProvider:     CapabilityFlag{Enabled: true},
						WorkspaceSymbolProvider:   CapabilityFlag{Enabled: true},
					},
				}, nil
			case "shutdown":
				return nil, nil
			case "textDocument/documentHighlight":
				return []DocumentHighlight{
					{Range: Range{Start: Position{Line: 2, Character: 4}, End: Position{Line: 2, Character: 9}}, Kind: HighlightWrite},
					{Range: Range{Start: Position{Line: 5, Character: 8}, End: Position{Line: 5, Character: 13}}, Kind: HighlightRead},
				}, nil
			case "textDocument/prepareCallHierarchy":
				return []CallHierarchyItem{{
					Name:           "HandleOrder",
					Kind:           SymbolMethod,
					Detail:         "service.go",
					URI:            uri,
					Range:          Range{Start: Position{Line: 10}, End: Position{Line: 20}},
					SelectionRange: Range{Start: Position{Line: 10, Character: 6}, End: Position{Line: 10, Character: 17}},
				}}, nil
			case "callHierarchy/incomingCalls":
				return []CallHierarchyIncomingCall{{
					From: CallHierarchyItem{
						Name:           "ServeHTTP",
						Kind:           SymbolMethod,
						URI:            uri,
						SelectionRange: Range{Start: Position{Line: 3, Character: 5}, End: Position{Line: 3, Character: 14}},
					},
					FromRanges: []Range{{Start: Position{Line: 6, Character: 2}, End: Position{Line: 6, Character: 13}}},
				}}, nil
			case "callHierarchy/outgoingCalls":
				return []CallHierarchyOutgoingCall{{
					To: CallHierarchyItem{
						Name:           "SaveOrder",
						Kind:           SymbolFunction,
						URI:            uri,
						SelectionRange: Range{Start: Position{Line: 25, Character: 5}, End: Position{Line: 25, Character: 14}},
					},
					FromRanges: []Range{{Start: Position{Line: 14, Character: 2}, End: Position{Line: 14, Character: 11}}},
				}}, nil
			case "textDocument/prepareTypeHierarchy":
				return []TypeHierarchyItem{{
					Name:           "OrderRepo",
					Kind:           SymbolStruct,
					URI:            uri,
					SelectionRange: Range{Start: Position{Line: 1, Character: 5}, End: Position{Line: 1, Character: 14}},
				}}, nil
			case "typeHierarchy/supertypes":
				return []TypeHierarchyItem{{
					Name:           "Repository",
					Kind:           SymbolInterface,
					URI:            uri,
					SelectionRange: Range{Start: Position{Line: 0, Character: 5}, End: Position{Line: 0, Character: 15}},
				}}, nil
			case "typeHierarchy/subtypes":
				return []TypeHierarchyItem{{
					Name:           "CachedOrderRepo",
					Kind:           SymbolStruct,
					URI:            uri,
					SelectionRange: Range{Start: Position{Line: 30, Character: 5}, End: Position{Line: 30, Character: 20}},
				}}, nil
			case "workspace/symbol":
				return []SymbolInformation{{
					Name:          "HandleOrder",
					Kind:          SymbolMethod,
					ContainerName: "OrderService",
					Location:      Location{URI: uri, Range: Range{Start: Position{Line: 10, Character: 6}}},
				}}, nil
			default:
				return nil, nil
			}
		},
	})
	srvConn.Start()
	defer srvConn.Close()

	client := NewClient(ClientOptions{
		ServerID: "test",
		RootPath: root,
		TransportFactory: TransportFactoryFunc(func(context.Context, LaunchConfig) (Transport, error) {
			return NewStreamTransport(clientEnd, nil), nil
		}),
	})
	if err := client.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer client.Shutdown(ctx)

	caps := client.Capabilities()
	if !caps.DocumentHighlightProvider.Enabled || !caps.CallHierarchyProvider.Enabled || !caps.TypeHierarchyProvider.Enabled {
		t.Fatalf("expected highlight + call/type hierarchy caps enabled, got %+v", caps)
	}

	hls, err := client.DocumentHighlights(ctx, uri, Position{Line: 2, Character: 5})
	if err != nil || len(hls) != 2 || hls[0].Kind != HighlightWrite || hls[1].Kind != HighlightRead {
		t.Fatalf("DocumentHighlights = %+v, err=%v", hls, err)
	}

	callRoots, err := client.PrepareCallHierarchy(ctx, uri, Position{Line: 10, Character: 8})
	if err != nil || len(callRoots) != 1 || callRoots[0].Name != "HandleOrder" {
		t.Fatalf("PrepareCallHierarchy = %+v, err=%v", callRoots, err)
	}
	inCalls, err := client.IncomingCalls(ctx, callRoots[0])
	if err != nil || len(inCalls) != 1 || inCalls[0].From.Name != "ServeHTTP" {
		t.Fatalf("IncomingCalls = %+v, err=%v", inCalls, err)
	}
	outCalls, err := client.OutgoingCalls(ctx, callRoots[0])
	if err != nil || len(outCalls) != 1 || outCalls[0].To.Name != "SaveOrder" {
		t.Fatalf("OutgoingCalls = %+v, err=%v", outCalls, err)
	}

	typeRoots, err := client.PrepareTypeHierarchy(ctx, uri, Position{Line: 1, Character: 7})
	if err != nil || len(typeRoots) != 1 || typeRoots[0].Name != "OrderRepo" {
		t.Fatalf("PrepareTypeHierarchy = %+v, err=%v", typeRoots, err)
	}
	supers, err := client.Supertypes(ctx, typeRoots[0])
	if err != nil || len(supers) != 1 || supers[0].Name != "Repository" {
		t.Fatalf("Supertypes = %+v, err=%v", supers, err)
	}
	subs, err := client.Subtypes(ctx, typeRoots[0])
	if err != nil || len(subs) != 1 || subs[0].Name != "CachedOrderRepo" {
		t.Fatalf("Subtypes = %+v, err=%v", subs, err)
	}

	wsSyms, err := client.WorkspaceSymbols(ctx, "Handle")
	if err != nil || len(wsSyms) != 1 || wsSyms[0].Name != "HandleOrder" {
		t.Fatalf("WorkspaceSymbols = %+v, err=%v", wsSyms, err)
	}
}
