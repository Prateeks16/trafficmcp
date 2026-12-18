package main

import (
	"flag"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"

	"github.com/Prateeks16/trafficmcp/internal/loopback"
	"github.com/Prateeks16/trafficmcp/internal/osint"
	"github.com/Prateeks16/trafficmcp/internal/shell"
)

// env prints the commands that make the programs in a terminal use the proxy
// and trust our CA. Only the shell itself can set its variables, so it has to
// run what we print.
func env(args []string) error {
	flags := flag.NewFlagSet("env", flag.ExitOnError)
	shellName := flags.String("shell", detectShell(), "`name` of the shell: "+shell.Names)
	unset := flags.Bool("unset", false, "remove the variables again")
	listen := flags.String("listen", defaultListen, "`address` of the proxy")
	parse(flags, args)

	if _, port, err := net.SplitHostPort(*listen); err != nil || port == "" || !loopback.IsLoopback(*listen) {
		return fmt.Errorf("-listen: %q is not a loopback address with a port, such as %s", *listen, defaultListen)
	}
	command := strings.Join(append([]string{"trafficmcp env"}, args...), " ")
	if *unset {
		return printText(shell.Unset(*shellName, command, proxyVars(*listen, "", "")))
	}

	authority, err := openCA()
	if err != nil {
		return err
	}
	bundle, err := authority.Bundle(osint.SystemRoots)
	if err != nil {
		return err
	}
	return printText(shell.Set(*shellName, command, proxyVars(*listen, authority.CertPath(), bundle)))
}

func detectShell() string {
	return shell.Detect(runtime.GOOS == "windows", os.Getenv)
}

func printText(text string, err error) error {
	if err == nil {
		fmt.Print(text)
	}
	return err
}

// proxyVars returns the variables that common programs read. There is no
// standard: some read only the names in capitals, and others only the small ones.
func proxyVars(address, cert, bundle string) []shell.Var {
	proxy := "http://" + address
	const direct = "localhost,127.0.0.1,::1" // what does not go through the proxy
	return []shell.Var{
		{Name: "HTTP_PROXY", Value: proxy},
		{Name: "HTTPS_PROXY", Value: proxy},
		{Name: "NO_PROXY", Value: direct},
		{Name: "http_proxy", Value: proxy},
		{Name: "https_proxy", Value: proxy},
		{Name: "no_proxy", Value: direct},

		// Node.js reads the variables above only if this is set. It adds our CA
		// to its own list of certificates.
		{Name: "NODE_USE_ENV_PROXY", Value: "1"},
		{Name: "NODE_EXTRA_CA_CERTS", Value: cert},

		// All others use the given file instead of their own list. So they need
		// the one that has the certificates of the system as well.
		{Name: "SSL_CERT_FILE", Value: bundle},      // OpenSSL, Go on Linux, Ruby, Rust
		{Name: "REQUESTS_CA_BUNDLE", Value: bundle}, // the Python package requests
		{Name: "CURL_CA_BUNDLE", Value: bundle},
		{Name: "GIT_SSL_CAINFO", Value: bundle},
	}
}
