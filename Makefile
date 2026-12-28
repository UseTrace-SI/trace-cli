.PHONY: build companions test test-companions lint test-structure test-sync test-sync-integration e2e perf bench search-eval
build:
	CGO_ENABLED=0 go build -o bin/trace ./cmd/trace
companions: build
	CGO_ENABLED=0 go -C ../trace-brain build -o ../trace-cli/bin/trace-brain ./cmd/trace-brain
	CGO_ENABLED=0 go -C ../trace-graph build -o ../trace-cli/bin/trace-graph ./cmd/trace-graph
test-companions:
	python3 scripts/companions_e2e.py
test:
	# Avoid other packages' builds/tests competing with the hook latency checks.
	# internal/cli needs more than the default ten minutes on a CI machine.
	go test -race -p 1 -timeout 40m ./...
test-structure:
	CGO_ENABLED=1 go test -race -tags treesitter ./internal/structure ./internal/engine
test-sync:
	go test -count=1 -race ./internal/syncclient
test-sync-integration:
	test -d ../trace-platform
	go test -count=1 -race -tags syncintegration ./internal/syncclient
	npm --prefix ../trace-platform run check
lint:
	python3 -c "import ast; from pathlib import Path; ast.parse(Path('scripts/check_line_history.py').read_text())"
	python3 -c "import ast; from pathlib import Path; ast.parse(Path('scripts/companions_e2e.py').read_text()); ast.parse(Path('scripts/attribution_bench.py').read_text()); ast.parse(Path('scripts/search_eval.py').read_text()); [ast.parse(Path('scripts', name + '.py').read_text()) for name in ('live_features', 'live_acceptance', 'record_acceptance', 'released_capabilities')]"
	@files="$$(gofmt -l .)"; if [ -n "$$files" ]; then echo "gofmt required for:"; echo "$$files"; exit 1; fi
	go mod tidy -diff
	go vet ./...
	staticcheck ./...
e2e:
	./scripts/e2e.sh
perf:
	./scripts/perf.sh
bench: build
	python3 scripts/attribution_bench.py --trace bin/trace
search-eval: build
	python3 scripts/search_eval.py --trace bin/trace --fixture

# Packaging checks (see .github/workflows/packaging.yml). The installer tests
# use pwsh when it is installed and the PowerShell container image otherwise;
# the flake check runs in the Nix container image.
.PHONY: test-install-ps1 lint-install-ps1 test-nix
test-install-ps1:
	./scripts/install_ps1_test.sh
lint-install-ps1:
	./scripts/install_ps1_test.sh -Lint -InstallAnalyzer
test-nix:
	./scripts/nix_flake_test.sh
