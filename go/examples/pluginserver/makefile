# Copyright 2026 Attimis Corporation
# SPDX-License-Identifier: Apache-2.0 OR Apache-2.0 WITH LLVM-exception

# Builds the example plugin server in this directory:
# bin/$(GOOS)/$(GOARCH)/pluginserver-$(VERSION)
#
#	make                            build for this machine
#	make GOOS=linux GOARCH=amd64    build for another system and architecture
#	make test                       test the examples
#	make run                        build and run, ADDR and LOGLEVEL may be given
#	make clean                      remove bin

TARGET := pluginserver
TOPDIR ?= $(shell git rev-parse --show-toplevel)
SRCS := $(wildcard *.go)

# the tag if there is one, else the short commit
VERSION ?= $(shell git describe --tags --always)

# go env gives the values of this machine unless they are set by the caller
GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)
export GOOS GOARCH

BIN := $(CURDIR)/bin
DEST_PATH := $(BIN)/$(GOOS)/$(GOARCH)

ADDR ?= 127.0.0.1:9900
LOGLEVEL ?= info

.PHONY: all $(TARGET) test run clean

# go build decides by itself whether the binary is up to date
$(TARGET): $(SRCS)
	go build -o $(DEST_PATH)/$(TARGET)-$(VERSION) $(SRCS)

all: $(TARGET)

# the tests run on this machine, whatever the build is for
test:
	cd $(TOPDIR)/go && GOOS= GOARCH= go test ./examples/...

run: $(TARGET)
	$(DEST_PATH)/$(TARGET)-$(VERSION) -a $(ADDR) -l $(LOGLEVEL)

clean:
	rm -fR "$(BIN)"
