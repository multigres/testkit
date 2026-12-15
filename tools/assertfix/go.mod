// A nested module on purpose: this tool needs golang.org/x/tools, and testkit
// is a library whose dependency graph is part of its pitch. Nothing that
// imports testkit/assert should inherit an analysis framework.
module github.com/multigres/testkit/tools/assertfix

go 1.27

toolchain go1.27.5

require golang.org/x/tools v0.54.0

require (
	golang.org/x/mod v0.44.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
)
