package caravan_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/wagons"
)

// TestListWagons shows each row of what ListWagons returns.
func TestListWagons(t *testing.T) {
	const good = "from caravan_rpc import wagon\n@wagon\nclass Billing: pass\n"
	tree := fstest.MapFS{
		"good/a.py":    {Data: []byte(good)},
		"warned/a.py":  {Data: []byte("from caravan_rpc import wagon\ndef f():\n    @wagon\n    class Inner: pass\n")},
		"faulty/a.py":  {Data: []byte(good)},
		"faulty/b.py":  {Data: []byte("from caravan_rpc import wagon\n@wagon(local=True)\nclass Old: pass\n")},
		"empty/README": {Data: []byte("no source\n")},
	}
	for _, c := range []struct {
		dir   string
		rows  int
		codes []string
		bad   bool
	}{
		{"good", 1, nil, false},
		{"empty", 0, nil, false},
		{"warned", 0, []string{"wagons.marker-not-listed"}, false},
		{"faulty", 1, []string{"wagons.marker-malformed"}, true},
		{"nowhere", 0, []string{"wagons.root-unreadable"}, true},
	} {
		list, ds, err := caravan.ListWagons(context.Background(), tree, wagons.Options{Dir: c.dir})
		if err != nil || list == nil {
			t.Errorf("%s: list %v, error %v", c.dir, list, err)
			continue
		}
		var codes []string
		for _, d := range ds {
			codes = append(codes, d.Code)
		}
		if list.Root != c.dir || len(list.Wagons) != c.rows || !reflect.DeepEqual(codes, c.codes) || ds.HasErrors() != c.bad {
			t.Errorf("%s: root %q, %d rows, codes %q, errors %v", c.dir, list.Root, len(list.Wagons), codes, ds.HasErrors())
		}
		if !reflect.DeepEqual(list.Diagnostics, ds) {
			t.Errorf("%s: the list holds %v and %v was returned", c.dir, list.Diagnostics, ds)
		}
	}

	list, ds, err := caravan.ListWagons(context.Background(), tree, wagons.Options{Dir: "../good"})
	var refused *caravan.Error
	if list != nil || !errors.As(err, &refused) || refused.Kind != caravan.ErrInvalid || refused.Op != "wagons" ||
		len(ds) != 1 || ds[0].Code != "wagons.options-invalid" || !reflect.DeepEqual(refused.Diagnostics, ds) {
		t.Errorf("invalid options: list %v, diagnostics %v, error %v", list, ds, err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	list, ds, err = caravan.ListWagons(ctx, tree, wagons.Options{})
	if list != nil || ds != nil || !errors.Is(err, context.Canceled) || errors.As(err, &refused) {
		t.Errorf("cancelled: list %v, diagnostics %v, error %v", list, ds, err)
	}
}
