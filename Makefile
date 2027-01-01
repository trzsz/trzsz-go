BIN_DIR := ./bin
BIN_DST := /usr/bin
WASM_ASSETS ?= wasm/assets

ifdef GOOS
	ifeq (${GOOS}, windows)
		WIN_TARGET := True
	endif
else
	ifeq (${OS}, Windows_NT)
		WIN_TARGET := True
	endif
endif

ifdef WIN_TARGET
	TRZ := trz.exe
	TSZ := tsz.exe
	TRZSZ := trzsz.exe
else
	TRZ := trz
	TSZ := tsz
	TRZSZ := trzsz
endif

ifeq (${OS}, Windows_NT)
	RM := PowerShell -Command Remove-Item -Force
	GO_TEST := go test
else
	RM := rm -f
	GO_TEST := ${shell basename `which gotest 2>/dev/null` 2>/dev/null || echo go test}
endif

.PHONY: all clean test install wasm-assets

all: ${BIN_DIR}/${TRZ} ${BIN_DIR}/${TSZ} ${BIN_DIR}/${TRZSZ}

wasm-assets:
	mkdir -p "$(WASM_ASSETS)"
	GOOS=js GOARCH=wasm go build -o "$(WASM_ASSETS)/trzsz-filter.wasm" ./cmd/trzsz-wasm
	cp "$$(go env GOROOT)/lib/wasm/wasm_exec.js" "$(WASM_ASSETS)/"
	cp "$$(go env GOROOT)/LICENSE" "$(WASM_ASSETS)/"

${BIN_DIR}/${TRZ}: $(wildcard ./cmd/trz/*.go ./trzsz/*.go) go.mod go.sum
	go build -o ${BIN_DIR}/ ./cmd/trz

${BIN_DIR}/${TSZ}: $(wildcard ./cmd/tsz/*.go ./trzsz/*.go) go.mod go.sum
	go build -o ${BIN_DIR}/ ./cmd/tsz

${BIN_DIR}/${TRZSZ}: $(wildcard ./cmd/trzsz/*.go ./trzsz/*.go) go.mod go.sum
	go build -o ${BIN_DIR}/ ./cmd/trzsz

clean:
	$(foreach f, $(wildcard ${BIN_DIR}/*), $(RM) $(f);)

test:
	${GO_TEST} -p 1 -v -count=1 ./...

install: all
ifdef WIN_TARGET
	@echo install target is not supported for Windows
else
	@mkdir -p ${DESTDIR}${BIN_DST}
	cp ${BIN_DIR}/trz ${DESTDIR}${BIN_DST}/
	cp ${BIN_DIR}/tsz ${DESTDIR}${BIN_DST}/
	cp ${BIN_DIR}/trzsz ${DESTDIR}${BIN_DST}/
endif
