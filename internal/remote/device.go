package remote

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/arocomputer/tap/v2/internal/files"
)

const (
	// Execution devices use the servers; admin devices also change them and sign in to them.
	Execution = "execution"
	Admin     = "admin"

	maxDevices = 64
	// maxGuesses bounds the wrong codes one run of the host takes.
	maxGuesses = 20
	codeLife   = 15 * time.Minute
)

// Device is one paired machine. The host keeps only a hash of its token.
type Device struct {
	ID        string    `json:"-"`
	Name      string    `json:"name"`
	Role      string    `json:"role"`
	TokenHash string    `json:"tokenHash"`
	AddedAt   time.Time `json:"addedAt"`
}

type deviceFile struct {
	Devices map[string]Device `json:"devices"`
}

func devicesPath(path string) string { return path + ".devices.json" }

func readDevices(path string) (*deviceFile, error) {
	f := &deviceFile{}
	b, err := files.ReadPrivate(devicesPath(path))
	if err != nil {
		return nil, err
	}
	if b != nil && json.Unmarshal(b, f) != nil {
		return nil, fmt.Errorf("%s is damaged; remove it and pair the devices again", devicesPath(path))
	}
	if f.Devices == nil {
		f.Devices = map[string]Device{}
	}
	return f, nil
}

func editDevices(path string, change func(map[string]Device) error) error {
	return files.Locked(devicesPath(path), func() error {
		f, err := readDevices(path)
		if err != nil {
			return err
		}
		if err = change(f.Devices); err != nil {
			return err
		}
		b, err := json.Marshal(f)
		if err != nil {
			return err
		}
		return files.Replace(devicesPath(path), append(b, '\n'))
	})
}

// Devices lists the machines paired with this one, by name.
func Devices(path string) ([]Device, error) {
	f, err := readDevices(path)
	if err != nil {
		return nil, err
	}
	out := []Device{}
	for id, device := range f.Devices {
		device.ID = id
		out = append(out, device)
	}
	slices.SortFunc(out, func(a, b Device) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) })
	return out, nil
}

// Revoke forgets a device, whose next request is then refused, and reports whether it was there.
func Revoke(path, id string) (revoked bool, err error) {
	err = editDevices(path, func(devices map[string]Device) error {
		_, revoked = devices[id]
		delete(devices, id)
		return nil
	})
	return revoked, err
}

// role gives what a token's device may do, or nothing for a token that is not known. The file
// is read every time, so revoking a device takes effect at once.
func role(path, token string) string {
	f, err := readDevices(path)
	if err != nil || token == "" {
		return ""
	}
	for _, device := range f.Devices {
		if subtle.ConstantTimeCompare([]byte(hash(token)), []byte(device.TokenHash)) == 1 {
			return device.Role
		}
	}
	return ""
}

func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// codes are the pairing codes of one run of the host: one for each role, good for one device
// and a short while.
type codes struct {
	path    string
	mu      sync.Mutex
	byRole  map[string]string
	expires time.Time
	guesses int
}

func newCodes(path string) *codes {
	return &codes{path: path, byRole: map[string]string{Admin: rand.Text(), Execution: rand.Text()}, expires: time.Now().Add(codeLife)}
}

// enroll trades a code for a device's id and token. A code is spent only once it has enrolled a
// device, so a refused name can be corrected.
func (c *codes) enroll(code, name, role string) (id, token string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	want := c.byRole[role]
	if want == "" || time.Now().After(c.expires) || c.guesses >= maxGuesses {
		return "", "", errors.New("there is no such pairing code any more")
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(want)) != 1 {
		c.guesses++
		return "", "", errors.New("the pairing code is wrong")
	}
	if name = strings.TrimSpace(name); name == "" || len(name) > 80 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", "", errors.New("a device's name is 1 to 80 characters")
	}
	id, token = rand.Text()[:12], rand.Text()+rand.Text()
	err = editDevices(c.path, func(devices map[string]Device) error {
		if len(devices) >= maxDevices {
			return fmt.Errorf("at most %d devices can be paired; revoke one first", maxDevices)
		}
		devices[id] = Device{Name: name, Role: role, TokenHash: hash(token), AddedAt: time.Now().UTC()}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	delete(c.byRole, role)
	return id, token, nil
}

// identity gives the certificate this machine shows: the one from the files given, or its own,
// made on first use. Devices trust exactly that certificate, so it must outlive restarts.
func identity(path, certFile, keyFile string) (tls.Certificate, error) {
	if certFile != "" || keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return cert, errors.New("cannot use the certificate in --tls-cert and --tls-key")
		}
		return cert, nil
	}
	certPath, keyPath := path+".device.crt", path+".device.key"
	var cert tls.Certificate
	err := files.Locked(keyPath, func() error {
		key, err := files.ReadPrivate(keyPath)
		if err != nil {
			return err
		}
		if key == nil {
			if key, err = newIdentity(certPath, keyPath); err != nil {
				return err
			}
		}
		public, err := os.ReadFile(certPath)
		if err != nil {
			return fmt.Errorf("cannot read %s", certPath)
		}
		if cert, err = tls.X509KeyPair(public, key); err != nil {
			return fmt.Errorf("%s and %s do not belong together; remove both and pair the devices again", certPath, keyPath)
		}
		return nil
	})
	return cert, err
}

func newIdentity(certPath, keyPath string) (key []byte, err error) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	serial := make([]byte, 16)
	_, _ = rand.Read(serial)
	template := x509.Certificate{SerialNumber: new(big.Int).SetBytes(serial), Subject: pkix.Name{CommonName: "tap remote"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, DNSNames: []string{"localhost"}}
	cert, err := x509.CreateCertificate(rand.Reader, &template, &template, public, private)
	if err != nil {
		return nil, err
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return nil, err
	}
	key = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded})
	if err = files.Replace(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})); err != nil {
		return nil, err
	}
	return key, files.Replace(keyPath, key)
}
