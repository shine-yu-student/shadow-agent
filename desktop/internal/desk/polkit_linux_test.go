package desk

import (
	"os"
	"reflect"
	"testing"
)

func TestPolkitLocalOnly(t *testing.T) {
	missing := func(string) (os.FileInfo, error) { return nil, os.ErrNotExist }
	present := func(path string) (os.FileInfo, error) {
		if path != "/usr/bin/pkexec" {
			t.Fatal(path)
		}
		return os.Stat("/usr/bin/id")
	}
	for _, args := range [][]string{nil, {"id"}, {"./run"}, {"/tmp/fake"}, {"/etc/hosts"}} {
		if _, e := localPolkit(args, present); e == nil {
			t.Fatal(args)
		}
	}
	if _, e := localPolkit([]string{"/usr/bin/id"}, missing); e == nil {
		t.Fatal("missing pkexec")
	}
	got, e := localPolkit([]string{"/usr/bin/id", "-u"}, present)
	if e != nil || !reflect.DeepEqual(got, []string{"/usr/bin/pkexec", "--disable-internal-agent", "/usr/bin/id", "-u"}) {
		t.Fatal(e, got)
	}
}
