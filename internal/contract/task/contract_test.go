package task

import (
	"bytes"
	"os"
	"testing"
)

//go:generate cp contract.go ../../../sdk/plugin-go/task/contract.go

func TestSDKTaskContract(t *testing.T) {
	host, err := os.ReadFile("contract.go")
	if err != nil {
		t.Fatal(err)
	}
	sdk, err := os.ReadFile("../../../sdk/plugin-go/task/contract.go")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(host, sdk) {
		t.Fatal("task contract drift: go generate ./internal/contract/task")
	}
}
