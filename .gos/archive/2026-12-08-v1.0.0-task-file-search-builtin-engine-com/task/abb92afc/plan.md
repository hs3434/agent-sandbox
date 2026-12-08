# Plan — builtin search engine

### Wave 1

#### T1: builtin walker in companion + RPC swap
**Covers**: D-46, D-47
**Files**: pkg/companion/filesvc.go, pkg/companion/filesvc_test.go, pkg/shell/search.go, pkg/shell/search_test.go, pkg/shell/dialect.go, internal/orchestrator/face.go, cmd/sandboxd/adapters.go, cmd/sandboxd-server/main.go, internal/mcpserver/tools.go, pkg/container/backend.go, pkg/remote/companion_client.go
**Done when**: fileSearchCeiled is the builtin walker (path:line:content out, dir skips, binary sniff, global limit, ctx cancel); rg/grep command builders and ErrRGNotFound deleted; orchestrator FileSearch routes machines via file.search RPC and docker via host-side walk; engine="builtin"; build+vet green both GOOS.

#### T2: assets + dual-machine swap
**Covers**: D-46, D-47
**Files**: cmd/sandboxd/assets/manifest.json, cmd/sandboxd/assets/sandboxd-server-linux, cmd/sandboxd/assets/sandboxd-server-windows
**Done when**: build.sh regenerates; daemon restart swaps both machines to the new sha (boot or lazy path); status companion-connected.

#### T3: real-machine proof both axes
**Covers**: D-46, D-47
**Files**: CHANGELOG.md
**Done when**: linux axis content search matches; win axis content search matches with NO rg/grep dependence; files search + glob + limit + CJK pattern verified; docker-axis workdir search verified; engine field = builtin.

#### T4: gates + changelog + push
**Covers**: D-46, D-47
**Files**: CHANGELOG.md
**Done when**: gos gate all exit 0; changelog lint clean; gos push lands.
