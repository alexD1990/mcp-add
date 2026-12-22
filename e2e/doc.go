// Package e2e tests the built mcp program from the outside, the way a user
// and an app use it, with a home folder of its own. It needs git, node, npm,
// python3 with pytest, and the tags of older versions, so it only runs when
// asked:
//
//	go test -tags e2e -count=1 -v ./e2e
//
// Linux only, and not in WSL, where mcp also finds the real Windows apps.
package e2e
