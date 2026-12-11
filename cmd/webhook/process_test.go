package main

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// Run the real main in an isolated subprocess, including flag parsing, TLS,
// informer startup, signal handling, and process exit on fatal errors.
func TestMainProcessHelper(t *testing.T) {
	if os.Getenv("WEBHOOK_MAIN_PROCESS_HELPER") != "1" {
		return
	}
	var args []string
	for i, arg := range os.Args {
		if arg == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	os.Args = append([]string{"webhook"}, args...)
	flag.CommandLine = flag.NewFlagSet("webhook", flag.ExitOnError)
	main()
}

type processFixture struct {
	dir, cert, key, kubeconfig, address string
	roots                               *x509.CertPool
}

func newProcessFixture(t *testing.T) *processFixture {
	t.Helper()
	dir := t.TempDir()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "webhook-test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	if err = os.WriteFile(certPath, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("invalid test certificate")
	}
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "missing credentials", http.StatusUnauthorized)
			return
		}
		if r.URL.Path != "/apis/tokenfiltering.openshift.io/v1alpha1/tokenlifetimepolicies" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("watch") == "true" {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, `{"apiVersion":"tokenfiltering.openshift.io/v1alpha1","kind":"TokenLifetimePolicyList","metadata":{"resourceVersion":"1"},"items":[{"apiVersion":"tokenfiltering.openshift.io/v1alpha1","kind":"TokenLifetimePolicy","metadata":{"name":"cluster","resourceVersion":"1"},"spec":{"maxExpiration":"1h","onExceed":"Deny"}}]}`)
	}))
	t.Cleanup(api.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw})
	cfg := clientcmdapi.Config{Clusters: map[string]*clientcmdapi.Cluster{"test": {Server: api.URL, CertificateAuthorityData: ca}}, AuthInfos: map[string]*clientcmdapi.AuthInfo{"test": {Token: "test-token"}}, Contexts: map[string]*clientcmdapi.Context{"test": {Cluster: "test", AuthInfo: "test"}}, CurrentContext: "test"}
	config, err := clientcmd.Write(cfg)
	if err != nil {
		t.Fatal(err)
	}
	kubeconfig := filepath.Join(dir, "kubeconfig")
	if err = os.WriteFile(kubeconfig, config, 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	return &processFixture{dir: dir, cert: certPath, key: keyPath, kubeconfig: kubeconfig, address: address, roots: roots}
}

type runningProcess struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
	log  string
}

func (p *runningProcess) output() string { data, _ := os.ReadFile(p.log); return string(data) }
func (f *processFixture) start(t *testing.T, extra ...string) *runningProcess {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestMainProcessHelper$"}
	// GOCOVERDIR alone handles early os.Exit paths, but successful test
	// binaries flush through testing's separate -test.gocoverdir setting.
	// Share only the intermediate directory; the parent writes the profile.
	if coverage := flag.Lookup("test.gocoverdir"); coverage != nil && coverage.Value.String() != "" {
		args = append(args, "-test.gocoverdir="+coverage.Value.String())
	}
	args = append(args, "--", "--listen="+f.address, "--tls-cert="+f.cert, "--tls-key="+f.key, "--kubeconfig="+f.kubeconfig)
	args = append(args, extra...)
	cmd := exec.Command(executable, args...)
	cmd.Env = append(os.Environ(), "WEBHOOK_MAIN_PROCESS_HELPER=1")
	logPath := filepath.Join(t.TempDir(), "process.log")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout = log
	cmd.Stderr = log
	p := &runningProcess{cmd: cmd, done: make(chan struct{}), log: logPath}
	if err = cmd.Start(); err != nil {
		_ = log.Close()
		t.Fatal(err)
	}
	go func() { p.err = cmd.Wait(); _ = log.Close(); close(p.done) }()
	t.Cleanup(func() {
		select {
		case <-p.done:
			return
		default:
		}
		_ = cmd.Process.Kill()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
			t.Error("subprocess did not exit after kill")
		}
	})
	return p
}
func (f *processFixture) client() *http.Client {
	return &http.Client{Timeout: time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: f.roots, MinVersion: tls.VersionTLS12}, DisableKeepAlives: true}}
}
func (f *processFixture) waitReady(t *testing.T, p *runningProcess) {
	t.Helper()
	client := f.client()
	defer client.CloseIdleConnections()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		response, err := client.Get("https://" + f.address + "/readyz")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		}
		select {
		case <-p.done:
			t.Fatalf("process exited before readiness: %v\n%s", p.err, p.output())
		case <-deadline.C:
			t.Fatalf("process did not become ready\n%s", p.output())
		case <-tick.C:
		}
	}
}
func (p *runningProcess) wait(t *testing.T, wantSuccess bool) {
	t.Helper()
	select {
	case <-p.done:
		if (p.err == nil) != wantSuccess {
			t.Fatalf("unexpected exit %v\n%s", p.err, p.output())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("process did not exit\n%s", p.output())
	}
}
func admissionBody(t *testing.T) []byte {
	t.Helper()
	seconds := int64(7200)
	raw, err := json.Marshal(authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &seconds}})
	if err != nil {
		t.Fatal(err)
	}
	review := admissionv1.AdmissionReview{TypeMeta: metav1.TypeMeta{APIVersion: "admission.k8s.io/v1", Kind: "AdmissionReview"}, Request: &admissionv1.AdmissionRequest{UID: "process-test", Resource: metav1.GroupVersionResource{Version: "v1", Resource: "serviceaccounts"}, SubResource: "token", Operation: admissionv1.Create, Namespace: "default", Name: "default", Object: kruntime.RawExtension{Raw: raw}}}
	body, err := json.Marshal(review)
	if err != nil {
		t.Fatal(err)
	}
	return body
}
func assertProcessDenial(t *testing.T, response *http.Response) {
	t.Helper()
	defer response.Body.Close()
	var review admissionv1.AdmissionReview
	if err := json.NewDecoder(response.Body).Decode(&review); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || review.Response == nil || review.Response.Allowed || review.Response.UID != "process-test" || review.Response.Result == nil || review.Response.Result.Message != "requested 2h (7200s) exceeds max 1h (3600s)" {
		t.Fatalf("unexpected process response: %+v", review.Response)
	}
}

func TestProcessTLSAdmissionAndSIGTERM(t *testing.T) {
	f := newProcessFixture(t)
	p := f.start(t)
	f.waitReady(t, p)
	client := f.client()
	defer client.CloseIdleConnections()
	response, err := client.Post("https://"+f.address+"/mutate", "application/json", bytes.NewReader(admissionBody(t)))
	if err != nil {
		t.Fatal(err)
	}
	assertProcessDenial(t, response)
	for _, path := range []string{"/healthz", "/readyz"} {
		response, err := client.Get("https://" + f.address + path)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(response.Body)
		response.Body.Close()
		if readErr != nil || response.StatusCode != http.StatusOK || string(body) != "ok" {
			t.Fatalf("%s: HTTP %d, body %q, error %v", path, response.StatusCode, body, readErr)
		}
	}
	response, err = client.Get("https://" + f.address + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	var metrics map[string]json.RawMessage
	decodeErr := json.NewDecoder(response.Body).Decode(&metrics)
	response.Body.Close()
	if response.StatusCode != http.StatusOK || decodeErr != nil {
		t.Fatalf("metrics response: HTTP %d, error %v", response.StatusCode, decodeErr)
	}
	for _, name := range []string{"allow", "deny", "mutate"} {
		var value int64
		if err := json.Unmarshal(metrics["token_lifetime_webhook_decisions_"+name], &value); err != nil {
			t.Fatal(err)
		}
		want := int64(0)
		if name == "deny" {
			want = 1
		}
		if value != want {
			t.Fatalf("%s counter = %d, want %d", name, value, want)
		}
	}
	oldTLS := f.client()
	oldTLS.Transport.(*http.Transport).TLSClientConfig.MaxVersion = tls.VersionTLS11
	oldTLS.Transport.(*http.Transport).TLSClientConfig.MinVersion = tls.VersionTLS10
	if response, err = oldTLS.Get("https://" + f.address + "/healthz"); err == nil {
		response.Body.Close()
		t.Fatal("accepted TLS older than 1.2")
	}
	oldTLS.CloseIdleConnections()
	if err = p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	p.wait(t, true)
	if response, err = client.Get("https://" + f.address + "/healthz"); err == nil {
		response.Body.Close()
		t.Fatal("listener remained available after shutdown")
	}
}

func TestProcessGracefulShutdownDrainsRequest(t *testing.T) {
	f := newProcessFixture(t)
	p := f.start(t)
	f.waitReady(t, p)
	conn, err := tls.Dial("tcp", f.address, &tls.Config{RootCAs: f.roots, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	body := admissionBody(t)
	_, err = fmt.Fprintf(conn, "POST /mutate HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\nContent-Length: %d\r\nExpect: 100-continue\r\nConnection: close\r\n\r\n", len(body))
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	request := &http.Request{Method: http.MethodPost}
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusContinue {
		t.Fatalf("wanted handler to begin reading body, HTTP %d", response.StatusCode)
	}
	if err = p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	// Wait until shutdown closes the listener, while the request body is pending.
	deadline := time.Now().Add(3 * time.Second)
	for {
		probe, err := net.DialTimeout("tcp", f.address, 50*time.Millisecond)
		if err != nil {
			break
		}
		probe.Close()
		if time.Now().After(deadline) {
			t.Fatal("shutdown did not close listener")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-p.done:
		t.Fatalf("process exited before active request completed: %v\n%s", p.err, p.output())
	default:
	}
	if _, err = conn.Write(body); err != nil {
		t.Fatal(err)
	}
	response, err = http.ReadResponse(reader, request)
	if err != nil {
		t.Fatalf("active request lost during shutdown: %v\n%s", err, p.output())
	}
	assertProcessDenial(t, response)
	p.wait(t, true)
}

// Exercise the real ten-second production deadline, without shortening it via
// a test-only flag. Expect: 100-continue proves the handler is waiting on a body.
func TestProcessShutdownTimeoutClosesStuckRequest(t *testing.T) {
	f := newProcessFixture(t)
	p := f.start(t)
	f.waitReady(t, p)
	conn, err := tls.Dial("tcp", f.address, &tls.Config{RootCAs: f.roots, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprint(conn, "POST /mutate HTTP/1.1\r\nHost: localhost\r\nContent-Length: 100\r\nExpect: 100-continue\r\nConnection: close\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	request := &http.Request{Method: http.MethodPost}
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusContinue {
		t.Fatalf("handler not reading body: HTTP %d", response.StatusCode)
	}
	started := time.Now()
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
		if p.err != nil {
			t.Fatalf("shutdown failed: %v\n%s", p.err, p.output())
		}
	case <-time.After(17 * time.Second):
		t.Fatalf("stuck request prevented process exit\n%s", p.output())
	}
	if time.Since(started) < 9*time.Second {
		t.Fatalf("process exited before grace period elapsed\n%s", p.output())
	}
	if !strings.Contains(p.output(), "graceful shutdown failed: context deadline exceeded") {
		t.Fatalf("timeout did not trigger force-close fallback\n%s", p.output())
	}
	if response, err := http.ReadResponse(reader, request); err == nil {
		response.Body.Close()
		t.Fatalf("stuck request unexpectedly received HTTP %d", response.StatusCode)
	} else if timeout, ok := err.(net.Error); ok && timeout.Timeout() {
		t.Fatalf("connection remained open after shutdown: %v", err)
	}
}

func TestProcessStartupFailures(t *testing.T) {
	for _, name := range []string{"missing certificate", "invalid certificate", "missing key", "occupied listener", "invalid kubeconfig", "invalid API server CA"} {
		t.Run(name, func(t *testing.T) {
			f := newProcessFixture(t)
			var extra []string
			want := "server failed"
			switch name {
			case "missing certificate":
				extra = []string{"--tls-cert=" + filepath.Join(f.dir, "missing")}
			case "missing key":
				extra = []string{"--tls-key=" + filepath.Join(f.dir, "missing-key")}
			case "invalid certificate":
				bad := filepath.Join(f.dir, "bad.pem")
				if err := os.WriteFile(bad, []byte("invalid PEM"), 0600); err != nil {
					t.Fatal(err)
				}
				extra = []string{"--tls-cert=" + bad}
			case "occupied listener":
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Close()
				extra = []string{"--listen=" + listener.Addr().String()}
			case "invalid kubeconfig":
				extra = []string{"--kubeconfig=" + filepath.Join(f.dir, "missing")}
				want = "failed to build kubeconfig"
			case "invalid API server CA":
				config, err := clientcmd.LoadFromFile(f.kubeconfig)
				if err != nil {
					t.Fatal(err)
				}
				// The kubeconfig is valid, but transport construction must
				// reject CA data that contains no certificates.
				config.Clusters["test"].CertificateAuthorityData = []byte("invalid PEM")
				if err := clientcmd.WriteToFile(*config, f.kubeconfig); err != nil {
					t.Fatal(err)
				}
				want = "failed to create dynamic client"
			}
			p := f.start(t, extra...)
			p.wait(t, false)
			if !strings.Contains(p.output(), want) {
				t.Fatalf("missing startup diagnostic %q:\n%s", want, p.output())
			}
		})
	}
}
