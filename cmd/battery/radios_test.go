package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hobbyquaker/ccu-addon-kit/go/litesource"
)

type fakeIfaces []litesource.Interface

func (f fakeIfaces) Interfaces(context.Context) ([]litesource.Interface, error) { return f, nil }

type failIfaces struct{}

func (failIfaces) Interfaces(context.Context) ([]litesource.Interface, error) {
	return nil, fmt.Errorf("boom")
}

func TestLogRadios(t *testing.T) {
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }

	// BidCos-RF is named but does not answer yet: said so
	waiting := logRadios(context.Background(), fakeIfaces{{Name: "HmIP-RF", Running: true}, {Name: "BidCos-RF"}, {Name: "VirtualDevices"}}, logf)
	if strings.Join(waiting, ",") != "BidCos-RF" {
		t.Errorf("waiting = %v", waiting)
	}
	if len(logs) != 1 || logs[0] != "battery: recording the interfaces BidCos-RF (not answering yet), HmIP-RF" {
		t.Errorf("logs = %q", logs)
	}

	logs = nil
	if waiting := logRadios(context.Background(), fakeIfaces{{Name: "HmIP-RF", Running: true}, {Name: "BidCos-RF", Running: true}}, logf); len(waiting) != 0 {
		t.Errorf("waiting = %v", waiting)
	}
	if len(logs) != 1 || logs[0] != "battery: recording the interfaces BidCos-RF, HmIP-RF" {
		t.Errorf("logs = %q", logs)
	}

	logs = nil
	logRadios(context.Background(), fakeIfaces{{Name: "VirtualDevices", Running: true}}, logf)
	if len(logs) != 1 || logs[0] != "battery: no radio interface to record (BidCos-RF, HmIP-RF)" {
		t.Errorf("logs = %q", logs)
	}

	logs = nil
	if waiting := logRadios(context.Background(), failIfaces{}, logf); waiting != nil || len(logs) != 1 {
		t.Errorf("waiting = %v, logs = %q", waiting, logs)
	}
}
