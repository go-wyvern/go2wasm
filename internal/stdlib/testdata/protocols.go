package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/fcgi"
	"net/smtp"
	"strings"
)

func checkCGI() {
	r, err := cgi.RequestFromMap(map[string]string{
		"REQUEST_METHOD": "POST", "SERVER_PROTOCOL": "HTTP/1.1",
		"REQUEST_URI": "/cgi?q=1", "HTTP_HOST": "example.test",
		"HTTPS": "on", "REMOTE_ADDR": "127.0.0.1", "REMOTE_PORT": "1234",
		"CONTENT_LENGTH": "7", "CONTENT_TYPE": "text/plain", "HTTP_X_TEST": "value",
	})
	if err != nil || r.TLS == nil || !r.TLS.HandshakeComplete || r.URL.String() != "https://example.test/cgi?q=1" || r.Header.Get("X-Test") != "value" || r.RemoteAddr != "127.0.0.1:1234" || r.ContentLength != 7 {
		panic("CGI request variables")
	}
}

func writeRecord(w io.Writer, kind byte, data []byte) {
	header := []byte{1, kind, 0, 1, byte(len(data) >> 8), byte(len(data)), 0, 0}
	if _, err := w.Write(append(header, data...)); err != nil {
		panic(err)
	}
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

type pipeListener struct {
	c    net.Conn
	done chan struct{}
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }
func (l *pipeListener) Close() error   { close(l.done); return nil }
func (l *pipeListener) Accept() (net.Conn, error) {
	if l.c != nil {
		c := l.c
		l.c = nil
		return c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func checkFastCGI() {
	c, b := net.Pipe()
	l := &pipeListener{c: b, done: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fcgi.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/fast" || fcgi.ProcessEnv(r)["APP_ENV"] != "test" {
				panic("FastCGI request environment")
			}
			w.Header().Set("X-Test", "FastCGI")
			io.WriteString(w, "FastCGI works")
		}))
	}()
	writeRecord(c, 1, []byte{0, 1, 0, 0, 0, 0, 0, 0})
	var params []byte
	for _, pair := range [][2]string{{"REQUEST_METHOD", "GET"}, {"SERVER_PROTOCOL", "HTTP/1.1"}, {"REQUEST_URI", "/fast"}, {"HTTP_HOST", "example.test"}, {"APP_ENV", "test"}} {
		params = append(params, byte(len(pair[0])), byte(len(pair[1])))
		params = append(params, pair[0]...)
		params = append(params, pair[1]...)
	}
	writeRecord(c, 4, params)
	writeRecord(c, 4, nil)
	writeRecord(c, 5, nil)
	var output bytes.Buffer
	for {
		var header [8]byte
		if _, err := io.ReadFull(c, header[:]); err != nil {
			panic(err)
		}
		content := make([]byte, int(header[4])<<8|int(header[5]))
		if _, err := io.ReadFull(c, content); err != nil {
			panic(err)
		}
		if header[6] != 0 {
			if _, err := io.CopyN(io.Discard, c, int64(header[6])); err != nil {
				panic(err)
			}
		}
		if header[1] == 6 {
			output.Write(content)
		}
		if header[1] == 3 {
			break
		}
	}
	if !strings.Contains(output.String(), "X-Test: FastCGI") || !strings.Contains(output.String(), "FastCGI works") {
		panic("FastCGI response records")
	}
	c.Close()
	l.Close()
	<-done
}

func checkSMTP() {
	a, b := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer b.Close()
		reader := bufio.NewReader(b)
		fmt.Fprint(b, "220 localhost SMTP\r\n")
		for _, step := range [][2]string{
			{"EHLO client", "250-localhost\r\n250 AUTH PLAIN\r\n"},
			{"AUTH PLAIN AHVzZXIAcGFzcw==", "235 authenticated\r\n"},
			{"MAIL FROM:<sender@example.test>", "250 sender accepted\r\n"},
			{"RCPT TO:<recipient@example.test>", "250 recipient accepted\r\n"},
			{"DATA", "354 enter message\r\n"},
		} {
			line, err := reader.ReadString('\n')
			if err != nil || strings.TrimSpace(line) != step[0] {
				panic("SMTP command sequence")
			}
			fmt.Fprint(b, step[1])
		}
		var message strings.Builder
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				panic(err)
			}
			if line == ".\r\n" {
				break
			}
			message.WriteString(line)
		}
		if message.String() != "Subject: test\r\n\r\nhello\r\n" {
			panic("SMTP message data")
		}
		fmt.Fprint(b, "250 queued\r\n")
		line, err := reader.ReadString('\n')
		if err != nil || strings.TrimSpace(line) != "QUIT" {
			panic("SMTP quit")
		}
		fmt.Fprint(b, "221 goodbye\r\n")
	}()
	c, err := smtp.NewClient(a, "localhost")
	if err != nil {
		panic(err)
	}
	if err := c.Hello("client"); err != nil {
		panic(err)
	}
	if err := c.Auth(smtp.PlainAuth("", "user", "pass", "localhost")); err != nil {
		panic(err)
	}
	if err := c.Mail("sender@example.test"); err != nil {
		panic(err)
	}
	if err := c.Rcpt("recipient@example.test"); err != nil {
		panic(err)
	}
	w, err := c.Data()
	if err != nil {
		panic(err)
	}
	io.WriteString(w, "Subject: test\n\nhello\n")
	if err := w.Close(); err != nil {
		panic(err)
	}
	if err := c.Quit(); err != nil {
		panic(err)
	}
	<-done
}

func main() {
	checkCGI()
	checkFastCGI()
	checkSMTP()
	fmt.Println("CGI, FastCGI and SMTP protocols pass")
}
