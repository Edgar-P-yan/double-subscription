.PHONY: test build check

test:
	go test -race -cover ./...

check:
	go vet ./...
	@test -z "$$(gofmt -l cmd internal)"

build:
	CGO_ENABLED=0 go build -trimpath -o bin/double ./cmd/double
