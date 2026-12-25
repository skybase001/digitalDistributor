.PHONY: test run linux
test:
	go test ./...
run:
	go run ./cmd/server
linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/digital-distributor ./cmd/server
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/xianyu-bridge ./cmd/xianyu
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/review ./cmd/review
