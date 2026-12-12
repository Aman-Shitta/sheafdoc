.PHONY: start stop test web e2e
start: ; ./scripts/start.sh
stop:  ; ./scripts/stop.sh
test:  ; go vet ./... && go test ./...
web:   ; cd web && bun install && bun run build && cp -R dist/. ../internal/webui/dist/
e2e:   ; ./scripts/e2e.py
