package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/queone/gkit/help"
	"github.com/queone/gkit/internal/notice"
)

const (
	programName    = "certgen"
	programVersion = "2.3.0"
)

// oidEmailAddress is the PKCS #9 emailAddress subject attribute.
var oidEmailAddress = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 1}

func helpText() string {
	return help.Doc{
		Name:        programName,
		Version:     programVersion,
		Description: "Generate a private key and CSR, plus a self-signed TLS certificate, for a common name",
		URL:         help.URL(programName),
		Sections: []help.Section{
			{Title: "Usage", Rows: []help.Row{
				{Form: programName + " [options] COMMON_NAME", Meaning: "Write COMMON_NAME.key, .csr, and .crt here after a confirmation prompt"},
				{Form: programName + " -s CSR_FILE", Meaning: "Print the CSR's subject, email, DNS names, and key, and check its signature"},
			},
				Lines: []string{
					"certgen never replaces a file: it writes nothing when any output file already exists.",
				}},
			{Title: "Options", Rows: []help.Row{
				{Form: "-c, --csr", Meaning: "Write only the key and a CSR with no DNS name, such as for a code-signing certificate"},
				{Form: "-e, --email EMAIL", Meaning: "Add EMAIL to the subject"},
				{Form: "-y, --yes", Meaning: "Skip the confirmation prompt"},
				{Form: "-s, --show CSR_FILE", Meaning: "Show what CSR_FILE requests, to confirm it before you submit it"},
			}},
			{Title: "Examples", Rows: []help.Row{
				{Form: programName + " www.example.com", Meaning: ""},
				{Form: programName + ` -c -e me@example.com "Jane Doe"`, Meaning: ""},
				{Form: programName + ` -s "Jane Doe.csr"`, Meaning: ""},
			}},
		},
	}.String()
}

// options holds the parsed command line.
type options struct {
	name  string
	email string
	csr   bool
	yes   bool
	show  string // CSR file to show; set only alone
}

// parseArgs parses options and the one COMMON_NAME argument, in any order.
// It refuses a COMMON_NAME that cannot name a file, because the files are named after it.
// -s takes its CSR file and allows no other option or argument.
func parseArgs(args []string) (options, error) {
	var o options
	var pos []string
	if len(args) > 0 && (args[0] == "-s" || args[0] == "--show") {
		if len(args) != 2 || strings.TrimSpace(args[1]) == "" {
			return o, fmt.Errorf("%s takes one CSR file and no other options", args[0])
		}
		o.show = args[1]
		return o, nil
	}
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		switch a {
		case "-c", "--csr":
			o.csr = true
		case "-y", "--yes":
			o.yes = true
		case "-e", "--email":
			if len(args) == 0 || strings.TrimSpace(args[0]) == "" || strings.HasPrefix(args[0], "-") {
				return o, fmt.Errorf("%s requires an email address, such as me@example.com", a)
			}
			o.email = strings.TrimSpace(args[0])
			args = args[1:]
		case "-s", "--show":
			return o, fmt.Errorf("%s takes one CSR file and no other options", a)
		default:
			return o, fmt.Errorf("unknown option %s", a)
		}
	}
	if len(pos) != 1 {
		return o, errors.New("expected one COMMON_NAME argument")
	}
	o.name = strings.TrimSpace(pos[0])
	if o.name == "" {
		return o, errors.New("COMMON_NAME is empty")
	}
	if problem := fileNameProblem(o.name, runtime.GOOS); problem != "" {
		return o, fmt.Errorf("COMMON_NAME %q %s; certgen names its files after it, so choose another name", o.name, problem)
	}
	return o, nil
}

// fileNameProblem says why name plus a .key, .csr, or .crt suffix cannot be
// one file in the current folder on goos, or returns "" when it can. A / on
// any system, and a \ on Windows, would put the file in another folder.
func fileNameProblem(name, goos string) string {
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f:
			return "contains a control character"
		case r == '/':
			return "contains /"
		case goos == "windows" && strings.ContainsRune(`\:*?"<>|`, r):
			return fmt.Sprintf("contains %c, which Windows does not allow in a file name", r)
		}
	}
	if len(name)+len(".key") > 255 {
		return "is longer than a file name can be"
	}
	if goos == "windows" {
		stem, _, _ := strings.Cut(name, ".")
		stem = strings.ToUpper(strings.TrimRight(stem, " "))
		reserved := stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" ||
			len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '0' && stem[3] <= '9'
		if reserved {
			return "is a device name that Windows does not allow as a file name"
		}
	}
	return ""
}

// subject returns the certificate subject: placeholder organization fields
// for TLS, the common name alone for a CSR, plus the email when given.
func (o options) subject() pkix.Name {
	n := pkix.Name{CommonName: o.name}
	if !o.csr {
		n.Country = []string{"US"}
		n.Province = []string{"NY"}
		n.Locality = []string{"New York"}
		n.Organization = []string{"My Org"}
		n.OrganizationalUnit = []string{"My Unit"}
	}
	if o.email != "" {
		n.ExtraNames = []pkix.AttributeTypeAndValue{{
			Type:  oidEmailAddress,
			Value: asn1.RawValue{Tag: asn1.TagIA5String, Bytes: []byte(o.email)},
		}}
	}
	return n
}

// outputs returns the files this run writes, in write order.
func (o options) outputs() []string {
	files := []string{o.name + ".key", o.name + ".csr"}
	if !o.csr {
		files = append(files, o.name+".crt")
	}
	return files
}

func main() {
	notice.Show()
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "-v", "--version":
			fmt.Printf("%s v%s\n", programName, programVersion)
			return
		case "-h", "-?", "--help":
			fmt.Print(helpText())
			return
		}
	}
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// run executes certgen with args and returns the exit code. It writes its
// files into the current folder.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	o, err := parseArgs(args)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n\n%s", programName, err, helpText())
		return 1
	}
	if o.show != "" {
		return showCSR(o.show, stdout, stderr)
	}
	files := o.outputs()
	for _, f := range files {
		if _, err := os.Lstat(f); err == nil {
			fmt.Fprintf(stderr, "%s: %s already exists; move or remove it, then run certgen again\n", programName, f)
			return 1
		} else if !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(stderr, "%s: check %s: %v\n", programName, f, err)
			return 1
		}
	}

	subj := o.subject()
	shown := subj
	shown.ExtraNames = nil
	fmt.Fprintf(stdout, "\nSubject: %s\n", shown.String())
	if o.email != "" {
		fmt.Fprintf(stdout, "Email:   %s\n", o.email)
	}
	if o.csr {
		fmt.Fprintf(stdout, "Files:   %s\n\n", strings.Join(files, ", "))
	} else {
		fmt.Fprintf(stdout, "DNS:     %s\nFiles:   %s\n\n", o.name, strings.Join(files, ", "))
	}
	if !o.yes {
		what := "a private key, a CSR, and a self-signed TLS certificate"
		if o.csr {
			what = "a private key and a CSR"
		}
		fmt.Fprintf(stdout, "Create %s for '%s'? Y/N ", what, o.name)
		resp, _ := bufio.NewReader(stdin).ReadString('\n')
		resp = strings.TrimSpace(resp)
		if resp != "Y" && resp != "y" {
			fmt.Fprintln(stdout, "\nAborted.")
			return 1
		}
	}

	if err := generate(o, subj); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", programName, err)
		return 1
	}
	fmt.Fprintln(stdout)
	for _, f := range files {
		if info, err := os.Stat(f); err == nil {
			fmt.Fprintf(stdout, "%s\t%d bytes\n", f, info.Size())
		}
	}
	if o.csr {
		fmt.Fprintf(stdout, "\nSubmit %s to the certificate authority, and keep %s private.\n", o.name+".csr", o.name+".key")
	} else {
		fmt.Fprintf(stdout, "\nUse the self-signed certificate with the key, or submit %s to a public CA.\n", o.name+".csr")
	}
	return 0
}

// generate creates the key, CSR, and, outside CSR mode, the self-signed
// certificate. On any failure it removes every file it created.
func generate(o options, subj pkix.Name) (err error) {
	var written []string
	defer func() {
		if err != nil {
			for _, f := range written {
				os.Remove(f)
			}
		}
	}()
	write := func(path, pemType string, der []byte, mode os.FileMode) error {
		created, err := writePEM(path, pemType, der, mode)
		if created {
			written = append(written, path)
		}
		return err
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return fmt.Errorf("generate RSA key: %w", err)
	}
	if err := write(o.name+".key", "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key), 0600); err != nil {
		return err
	}

	csrTemplate := x509.CertificateRequest{Subject: subj}
	if !o.csr {
		csrTemplate.DNSNames = []string{o.name}
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &csrTemplate, key)
	if err != nil {
		return fmt.Errorf("create CSR: %w", err)
	}
	if err := write(o.name+".csr", "CERTIFICATE REQUEST", csrDER, 0644); err != nil {
		return err
	}
	if o.csr {
		return nil
	}

	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		return fmt.Errorf("create serial number: %w", err)
	}
	certTemplate := x509.Certificate{
		SerialNumber:          serial,
		Subject:               subj,
		NotBefore:             time.Now(),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{o.name},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, &certTemplate, &certTemplate, &key.PublicKey, key)
	if err != nil {
		return fmt.Errorf("create self-signed certificate: %w", err)
	}
	return write(o.name+".crt", "CERTIFICATE", certDER, 0644)
}

// writePEM creates path, refusing an existing file, and writes one PEM block.
// created reports whether this call created path, even when a later write failed.
func writePEM(path, pemType string, der []byte, mode os.FileMode) (created bool, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, fmt.Errorf("%s already exists; move or remove it, then run certgen again", path)
		}
		return false, fmt.Errorf("create %s: %w", path, err)
	}
	if err := pem.Encode(f, &pem.Block{Type: pemType, Bytes: der}); err != nil {
		f.Close()
		return true, fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return true, fmt.Errorf("write %s: %w", path, err)
	}
	return true, nil
}

// showCSR prints what the CSR in path requests and checks its signature.
// It returns 1 when the file is not a valid, correctly signed CSR.
func showCSR(path string, stdout, stderr io.Writer) int {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "%s: read %s: %v\n", programName, path, err)
		return 1
	}
	der := data
	if b, _ := pem.Decode(data); b != nil {
		if b.Type != "CERTIFICATE REQUEST" && b.Type != "NEW CERTIFICATE REQUEST" {
			fmt.Fprintf(stderr, "%s: %s holds a %s, not a CSR\n", programName, path, b.Type)
			return 1
		}
		der = b.Bytes
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %s is not a CSR in PEM or DER form: %v\n", programName, path, err)
		return 1
	}

	emails := slices.Clone(csr.EmailAddresses)
	for _, n := range csr.Subject.Names {
		if v, ok := n.Value.(string); ok && n.Type.Equal(oidEmailAddress) && !slices.Contains(emails, v) {
			emails = append(emails, v)
		}
	}
	sig := "verified"
	sigErr := csr.CheckSignature()
	if sigErr != nil {
		sig = "INVALID: " + sigErr.Error()
	}
	fmt.Fprintf(stdout, "File:       %s\n", path)
	subj := csr.Subject
	// Email has its own line; String would print it again under a bare OID.
	subj.Names = slices.DeleteFunc(slices.Clone(subj.Names), func(n pkix.AttributeTypeAndValue) bool {
		return n.Type.Equal(oidEmailAddress)
	})
	fmt.Fprintf(stdout, "Subject:    %s\n", orNone(subj.String()))
	fmt.Fprintf(stdout, "Email:      %s\n", orNone(strings.Join(emails, ", ")))
	fmt.Fprintf(stdout, "DNS names:  %s\n", orNone(strings.Join(csr.DNSNames, ", ")))
	fmt.Fprintf(stdout, "Key:        %s\n", keyDescription(csr.PublicKey))
	fmt.Fprintf(stdout, "Signature:  %s, %s\n", csr.SignatureAlgorithm, sig)
	if sigErr != nil {
		return 1
	}
	return 0
}

// keyDescription names a public key's type and size.
func keyDescription(pub any) string {
	switch k := pub.(type) {
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA %d bits", k.N.BitLen())
	case *ecdsa.PublicKey:
		return "ECDSA " + k.Curve.Params().Name
	case ed25519.PublicKey:
		return "Ed25519"
	default:
		return fmt.Sprintf("%T", pub)
	}
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
