// Package deploy holds the deployment templates and nothing else.
//
// It declares no code. It exists so `go test ./...` reaches deploy_test.go,
// which asserts the templates keep agreeing with the program they deploy —
// the failure mode being a variable name or a path that is wrong in a way
// nothing notices until an operator's first boot.
package deploy
