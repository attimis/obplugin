// Copyright 2026 Attimis Corporation
// SPDX-License-Identifier: Apache-2.0 OR Apache-2.0 WITH LLVM-exception

package obplugin

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/attimis/noria/unstructured/header"
)

type (
	// Call is one plugin call
	Call struct {
		// Name of the plugin that is called
		Name Name
		// Action that calls the plugin
		Action Action
		// Meta of the message. A plugin may change it.
		Meta *MsgMeta
	}

	// Funcs is a plugin: an http.Handler that reads the message of a call,
	// gives it to the function of its kind and answers with the result.
	// A function changes the message in place: head, body and c.Meta.
	// A function that replaces the body closes the one it replaces.
	// A nil function leaves the message as it is: the zero Funcs is an echo plugin.
	//
	// A function runs after the answer has started, so its error aborts the stream.
	Funcs struct {
		// Request changes a request before it is sent to the data store
		Request func(c *Call, r *http.Request) error
		// Response changes a response of the data store
		Response func(c *Call, r *http.Response) error
	}
)

const (
	// EchoName is the usual name of the echo plugin, the zero Funcs
	EchoName Name = "echo"

	readHeaderTimeout = 10 * time.Second
	healthQuery       = "health"
)

// NewServer returns an HTTP/2-only (h2c) plugin server for plugins.
// HTTP/1.1 stays off: a plugin call streams the request and the response at
// the same time, and several calls share one connection.
// The server also answers the health probe, a GET or POST of "/?health".
func NewServer(addr string, plugins map[Name]http.Handler) *http.Server {
	var protos http.Protocols
	protos.SetUnencryptedHTTP2(true)
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+PathPrefix+"{name}/{action}", func(w http.ResponseWriter, r *http.Request) {
		handler, ok := plugins[Name(r.PathValue("name"))]
		if !ok {
			http.NotFound(w, r)

			return
		}
		handler.ServeHTTP(w, r)
	})
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		if !isHealth(r) {
			http.NotFound(w, r)

			return
		}
		w.WriteHeader(http.StatusOK)
	})

	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		Protocols:         &protos,
		ReadHeaderTimeout: readHeaderTimeout,
	}
}

// isHealth tells if r is the health probe: a probe names one thing and
// nothing else, so "?health&x" and "?health=1" are not probes
func isHealth(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		return false
	}
	q := r.URL.Query()
	values, ok := q[healthQuery]

	return ok && len(q) == 1 && len(values) == 1 && values[0] == ""
}

// ServeHTTP answers one plugin call
func (f Funcs) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	mt := MsgType(header.GetFirst(r.Header, header.HContentType))
	call := &Call{Name: Name(r.PathValue("name")), Action: Action(r.PathValue("action"))}
	var (
		write func() error
		err   error
	)
	switch mt {
	case MsgRequest:
		var in *http.Request
		call.Meta, in, err = ReadRequest(r.Context(), r.Body)
		write = func() error {
			if f.Request != nil {
				if err := f.Request(call, in); err != nil {
					closeBody(in.Body)

					return err
				}
			}

			return WriteRequest(w, call.Meta, in)
		}
	case MsgResponse:
		var in *http.Response
		call.Meta, in, err = ReadResponse(r.Body, nil) //nolint:bodyclose // closed by WriteResponse
		write = func() error {
			if f.Response != nil {
				if err := f.Response(call, in); err != nil {
					closeBody(in.Body)

					return err
				}
			}

			return WriteResponse(w, call.Meta, in)
		}
	default:
		http.Error(w, "unsupported content type", http.StatusUnsupportedMediaType)

		return
	}
	log := slog.With("plugin", call.Name.String(), "action", call.Action.String(), "msgtype", mt.String())
	if err != nil {
		log.Warn("plugin: unreadable message", "err", err)
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}
	header.Set(w.Header(), header.HContentType, mt)
	w.WriteHeader(http.StatusOK)
	// the answer starts before the message is read to its end: the call is full duplex
	if err := http.NewResponseController(w).Flush(); err != nil {
		log.Error("plugin: flush failed, aborting the stream", "err", err)
		panic(http.ErrAbortHandler)
	}
	if err := write(); err != nil {
		log.Error("plugin: write failed, aborting the stream", "err", err)
		panic(http.ErrAbortHandler) // reset the stream: the client MUST NOT see a clean end
	}
}
