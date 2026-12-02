## certgen
Generate a private key and CSR, plus a self-signed TLS certificate, for a common name.

### Why
Creates a private key and CSR, plus a self-signed TLS certificate, in one step, without remembering long `openssl` commands.
With `-c`, it writes only the key and a CSR for a certificate authority, such as Apple's Developer ID code-signing certificate.
It never replaces an existing key, CSR, or certificate.
With `-s`, it shows what a CSR requests, so you can confirm it before you submit it.

### Usage

```text
certgen v2.3.0
Generate a private key and CSR, plus a self-signed TLS certificate, for a common name
github.com/queone/gkit/tree/main/cmd/certgen

Usage
  certgen [options] COMMON_NAME  Write COMMON_NAME.key, .csr, and .crt here after a confirmation prompt
  certgen -s CSR_FILE            Print the CSR's subject, email, DNS names, and key, and check its signature

  certgen never replaces a file: it writes nothing when any output file already exists.

Options
  -c, --csr            Write only the key and a CSR with no DNS name, such as for a code-signing certificate
  -e, --email EMAIL    Add EMAIL to the subject
  -y, --yes            Skip the confirmation prompt
  -s, --show CSR_FILE  Show what CSR_FILE requests, to confirm it before you submit it
  -v, --version        Print certgen v2.3.0 and exit
  -h, -?, --help       Show this help and exit

Examples
  certgen www.example.com
  certgen -c -e me@example.com "Jane Doe"
  certgen -s "Jane Doe.csr"
```
