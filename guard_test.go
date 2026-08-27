// Suite-wide guarantees.
//
// Two of them, and both are enforced mechanically rather than by convention,
// because both are the kind of rule that holds right up until somebody adds one
// test in a hurry:
//
//	NO TEST MAY REACH THE INTERNET. An SDK suite that reaches the real API is a
//	suite that can send real mail, and mail sent from a test run is mail sent to
//	somebody. TestMain below replaces the dialer under http.DefaultTransport —
//	which is what the SDK's own default client uses — with one that refuses
//	anything that is not loopback. httptest servers still work; api.posthastemail.dev
//	does not.
//
//	NO TEST MAY NAME AN ADDRESS WE DO NOT OWN. An address in a test file is one
//	search-and-replace away from being an address in a request. Sending to a
//	mailbox we do not control is a spam-trap risk, and the reputation of the
//	sending IP is shared by every customer on it — so the allowed domains are the
//	ones RFC 2606 and RFC 6761 reserve for exactly this, and nothing else.

package posthaste

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// The text a blocked dial reports. Asserted below, so the guard is proven
// load-bearing rather than assumed to be.
const networkDenied = "the Posthaste Go suite attempted a real network connection"

func TestMain(m *testing.M) {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		fmt.Fprintln(os.Stderr,
			"http.DefaultTransport is not an *http.Transport; the no-network guard cannot be installed")
		os.Exit(1)
	}

	inner := transport.DialContext
	if inner == nil {
		dialer := &net.Dialer{Timeout: 30 * time.Second}
		inner = dialer.DialContext
	}
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if isLoopback(addr) {
			return inner(ctx, network, addr)
		}
		return nil, fmt.Errorf("%s to %s; every test must go through a local stub", networkDenied, addr)
	}

	os.Exit(m.Run())
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// TestTheDefaultClientReallyWouldReachTheInternet proves the guard above is
// load-bearing, not decorative.
//
// Without this, a broken guard would make every other test in the package look
// clean while a socket to the real API was in fact being opened.
func TestTheDefaultClientReallyWouldReachTheInternet(t *testing.T) {
	client, err := New(testKey, WithMaxRetries(0))
	if err != nil {
		t.Fatal(err)
	}
	if client.BaseURL() != DefaultBaseURL {
		t.Fatalf("BaseURL = %q; this test has to point at the real one", client.BaseURL())
	}

	_, err = client.Account.Me(context.Background(), nil)
	if err == nil {
		t.Fatal("a call to the real API succeeded — the suite is reaching the internet")
	}
	if !strings.Contains(err.Error(), networkDenied) {
		t.Fatalf("err = %v, want the guard's refusal; the dial was not blocked", err)
	}
	if !errors.Is(err, ErrConnection) {
		t.Fatalf("err = %v, want ErrConnection", err)
	}
}

// -- no real recipients ------------------------------------------------------

// RFC 2606 and RFC 6761. Reserved for documentation and testing, and guaranteed
// never to be delegated to a real mail host.
var allowedDomains = map[string]bool{
	"example.com": true, "example.org": true, "example.net": true, "localhost": true,
}

var allowedSuffixes = []string{".example", ".invalid", ".test", ".localhost"}

// Anything address-shaped: a local part, an @, and a dotted domain.
var addressPattern = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@([A-Za-z0-9.\-]+\.[A-Za-z]{2,})`)

func offendingDomains(text string) []string {
	seen := map[string]bool{}
	for _, match := range addressPattern.FindAllStringSubmatch(text, -1) {
		domain := strings.ToLower(match[1])
		if allowedDomains[domain] {
			continue
		}
		var allowed bool
		for _, suffix := range allowedSuffixes {
			if strings.HasSuffix(domain, suffix) {
				allowed = true
				break
			}
		}
		if !allowed {
			seen[domain] = true
		}
	}
	out := make([]string, 0, len(seen))
	for domain := range seen {
		out = append(out, domain)
	}
	sort.Strings(out)
	return out
}

func packageFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		switch filepath.Ext(path) {
		case ".go", ".md", ".json", ".mod":
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestTheScanFindsFilesAtAll(t *testing.T) {
	// So the check below cannot pass vacuously.
	files := packageFiles(t)
	if len(files) < 10 {
		t.Fatalf("the scan found only %d files: %v", len(files), files)
	}
	var foundSelf bool
	for _, file := range files {
		if file == "guard_test.go" {
			foundSelf = true
		}
	}
	if !foundSelf {
		t.Fatal("the scan does not read its own file, so it cannot police itself")
	}
}

func TestTheScanWouldCatchARealDomain(t *testing.T) {
	// A negative test for the guard itself. Without it, a broken regex would
	// make every file below "clean".
	//
	// The counterexample is ASSEMBLED rather than written out, so this file is
	// not the one exception to the rule it enforces — the scan below reads every
	// .go file in the package, this one included, and a literal here would have
	// to be excused with an exclusion that would then hide a real address.
	real := "someone@" + "gmail" + "." + "com"
	if got := offendingDomains("send to " + real); len(got) != 1 || got[0] != "gmail.com" {
		t.Fatalf("offendingDomains = %v, want [gmail.com]", got)
	}
	if got := offendingDomains("send to customer@example.com"); len(got) != 0 {
		t.Fatalf("example.com was flagged: %v", got)
	}
	if got := offendingDomains("send to billing@acme.example"); len(got) != 0 {
		t.Fatalf("a .example domain was flagged: %v", got)
	}
}

func TestNoFileNamesAnAddressAtADomainWeDoNotControl(t *testing.T) {
	for _, file := range packageFiles(t) {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if found := offendingDomains(string(raw)); len(found) > 0 {
			t.Errorf("%s names addresses at %v — use example.com or a .example domain (RFC 2606)",
				file, found)
		}
	}
}
