package main

import (
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/Prateeks16/trafficmcp/internal/ca"
	"github.com/Prateeks16/trafficmcp/internal/osint"
)

func openCA() (*ca.CA, error) {
	dir, err := ca.DefaultDir()
	if err != nil {
		return nil, err
	}
	return ca.Open(dir)
}

// truster is what "trust" and "untrust" work with.
type truster struct {
	store  osint.TrustStore
	ca     *ca.CA
	system string // as in runtime.GOOS
	out    io.Writer
}

func newTruster() (*truster, error) {
	authority, err := openCA()
	if err != nil {
		return nil, err
	}
	return &truster{store: osint.SystemTrust(), ca: authority, system: runtime.GOOS, out: os.Stdout}, nil
}

func trust(args []string) error {
	flags := flag.NewFlagSet("trust", flag.ExitOnError)
	status := flags.Bool("status", false, "only say whether the CA is trusted")
	parse(flags, args)
	t, err := newTruster()
	if err != nil {
		return err
	}
	if *status {
		return t.status()
	}
	return t.add()
}

func untrust(args []string) error {
	flags := flag.NewFlagSet("untrust", flag.ExitOnError)
	parse(flags, args)
	t, err := newTruster()
	if err != nil {
		return err
	}
	return t.remove()
}

func (t *truster) status() error {
	trusted, err := t.store.Contains(t.ca.GetRootCA())
	if err != nil {
		return err
	}
	answer := "not trusted"
	if trusted {
		answer = "trusted"
	}
	fmt.Fprintf(t.out, "%s by this system: %s (SHA-1 %s)\n", answer, t.ca.CertPath(), osint.Thumbprint(t.ca.GetRootCA()))
	return nil
}

func (t *truster) add() error {
	root := t.ca.GetRootCA()
	trusted, err := t.store.Contains(root)
	if err != nil {
		return err
	}
	if trusted {
		fmt.Fprintln(t.out, "The system trusts this CA already.")
		return nil
	}
	t.announce("trust")
	if err := t.install(root); err != nil {
		return t.explain(err)
	}
	fmt.Fprintln(t.out, "Done. Programs that run already may have to be restarted.")
	fmt.Fprintln(t.out)
	fmt.Fprint(t.out, trustNotes(t.system, t.ca.CertPath()))
	return nil
}

const windowsTrustHint = "Windows will now ask you to confirm installing the certificate. If no dialog appears, look for it in the taskbar."
const windowsTrustReminder = "Still waiting for the Windows certificate dialog. Look for it in the taskbar."

func (t *truster) install(root *x509.Certificate) error {
	if t.system != "windows" {
		return t.store.Add(root, t.ca.CertPath())
	}
	fmt.Fprintln(t.out, windowsTrustHint)
	result := make(chan error, 1)
	go func() { result <- t.store.Add(root, t.ca.CertPath()) }()
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case err := <-result:
		return err
	case <-timer.C:
		fmt.Fprintln(t.out, windowsTrustReminder)
		return <-result // Windows still accepts an answer to the original dialog.
	}
}

func (t *truster) remove() error {
	root := t.ca.GetRootCA()
	trusted, err := t.store.Contains(root)
	if err != nil {
		return err
	}
	// Where the user does it by hand, we know only one of the lists (see
	// osint.SystemTrust), so always show the steps.
	byHand := t.system != "windows" && t.system != "darwin"
	if !trusted && !byHand {
		fmt.Fprintln(t.out, "The system does not trust this CA, so there is nothing to remove.")
		return nil
	}
	t.announce("remove")
	if err := t.store.Remove(root); err != nil {
		return t.explain(err)
	}
	fmt.Fprintln(t.out, "Done. If you have added the CA to Firefox, remove it there as well.")
	return nil
}

// announce tells the user about the question that the system will ask, since an
// unexpected dialog about certificates should worry anybody.
func (t *truster) announce(action string) {
	thumbprint := osint.Thumbprint(t.ca.GetRootCA())
	switch t.system {
	case "windows":
		fmt.Fprintf(t.out, "Windows now asks whether to %s the certificate \"trafficmcp CA\". Its thumbprint (sha1) is\n%s.\nAnswer Yes if the dialog shows the same one.\n", action, thumbprint)
	case "darwin":
		fmt.Fprintf(t.out, "macOS may now ask for your password, to %s the certificate \"trafficmcp CA\".\n", action)
	}
}

// explain prints the steps if the user has to do it by hand, which is no error.
func (t *truster) explain(err error) error {
	var manual *osint.ManualError
	if !errors.As(err, &manual) {
		return err
	}
	fmt.Fprintf(t.out, "Run the commands for your system:\n\n%s\n%s", manual.Steps, trustNotes(t.system, t.ca.CertPath()))
	return nil
}

// trustNotes are things that a user of the CA has to know.
func trustNotes(system, certPath string) string {
	notes := "Firefox has its own list of certificates. "
	if system == "windows" || system == "darwin" {
		notes += "To let it use the one of the system, open about:config and set security.enterprise_roots.enabled to true. Or "
	} else {
		notes += "To "
	}
	return notes + fmt.Sprintf(`add the CA by hand:
Settings > Privacy & Security > Certificates > View Certificates > Authorities > Import,
choose %s, and tick "Trust this CA to identify websites".

Keep the file trafficmcp-ca.key next to it private. Whoever has it can read and change your HTTPS traffic.
When you no longer need trafficmcp, run "trafficmcp untrust".
`, certPath)
}
