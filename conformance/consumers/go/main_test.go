package main

import (
	"errors"
	"testing"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/wagons"
)

func TestList(t *testing.T) {
	record, complete, err := list(t.TempDir(), wagons.Options{})
	if err != nil || !complete || string(record) != `{"diagnostics":[],"excluded":[],"format":"build.caravanserai.wagons","root":".","schemaVersion":"0.1.0","wagons":[]}`+"\n" {
		t.Errorf("an empty directory: %s, complete %v, error %v", record, complete, err)
	}
	var refused *caravan.Error
	if _, _, err := list(".", wagons.Options{Dir: "/"}); !errors.As(err, &refused) || refused.Kind != caravan.ErrInvalid {
		t.Errorf("an invalid directory: %v", err)
	}
}
