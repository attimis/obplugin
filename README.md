# obplugin

The SDK for writing OneBucket plugins. A plugin receives every request before
it goes to the data store, and every response of the data store, and may
change them.

There is one directory per language.

| Directory | Language | Contents |
|---|---|---|
| `go/obplugin` | Go | The plugin protocol: a plugin server, and the caller side |
| `go/examples/imageconverter` | Go | An example plugin: grayscale or negative of JPEG and PNG objects |
| `go/examples/pluginserver` | Go | An example plugin server with the echo and the image converter plugins |

## The protocol

A plugin server speaks HTTP/2 without TLS (h2c), one stream per call.

- The service sends `POST /v1/{plugin_name}/{action}`. The action is
  `PreRequest` or `PostResponse`.
- The body is one line of JSON, then the HTTP/1.1 form of the request or
  response, with its body streamed. The JSON line carries the configuration
  the user gave to the plugin, the detected type of the body and, for a
  response, the name of the object.
- The plugin answers 200 with a body of the same kind, changed or not.
- A plugin that fails after it has started to answer aborts the stream.

The package comment of `go/obplugin` has the details.

## Writing a plugin in Go

```go
package main

import (
	"bytes"
	"io"
	"log"
	"net/http"

	"github.com/attimis/obplugin/go/obplugin"
)

// upper changes the response of the data store in place
func upper(c *obplugin.Call, r *http.Response) error {
	if c.Meta.Config.ExtraConf["mode"] != "upper" {
		return nil
	}
	raw, err := io.ReadAll(r.Body)
	r.Body.Close()
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(bytes.ToUpper(raw)))
	r.ContentLength = int64(len(raw))

	return nil
}

func main() {
	srv := obplugin.NewServer("127.0.0.1:9900", map[obplugin.Name]http.Handler{
		"upper": obplugin.Funcs{Response: upper},
	})
	log.Fatal(srv.ListenAndServe())
}
```

A plugin is an `obplugin.Funcs`: a `Request` function, a `Response` function,
or both. A function that is not set leaves the message as it is. An error
returned by a function aborts the call. The server answers the health probe
`/?health`.

## Running the example server

```sh
cd go/examples/pluginserver
make run
curl --http2-prior-knowledge 'http://127.0.0.1:9900/?health'
```

`make run ADDR=127.0.0.1:9911 LOGLEVEL=debug` changes the address and the log
level. The binary is built in `bin/$(GOOS)/$(GOARCH)` of that directory.

## Building

The Go module is `github.com/attimis/obplugin/go` and needs Go 1.24. It uses
four small packages of `github.com/attimis/noria`.

```sh
cd go
go test ./...
```

## License

Licensed under the Apache License 2.0 ([LICENSE](LICENSE)) or, at your option,
the Apache License 2.0 with LLVM Exceptions ([LICENSE-LLVM-exception](LICENSE-LLVM-exception)).

SPDX-License-Identifier: `Apache-2.0 OR Apache-2.0 WITH LLVM-exception`
