module github.com/kursatkaankara/fast_share

go 1.26.0

toolchain go1.27.5

require (
	filippo.io/cpace v0.0.0-20210101143347-24d601e2e469
	github.com/atotto/clipboard v0.1.4
	github.com/quic-go/quic-go v0.66.0
	golang.org/x/crypto v0.61.0
	golang.org/x/net v0.65.0
	golang.org/x/sys v0.51.0
)

require (
	github.com/gtank/ristretto255 v0.1.2 // indirect
	golang.org/x/mobile v0.0.0-20261210021432-8278c22f72ca // indirect
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/tools v0.54.0 // indirect
)

tool (
	golang.org/x/mobile/cmd/gobind
	golang.org/x/mobile/cmd/gomobile
)
