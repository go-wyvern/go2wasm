package go2wasm_test

import (
	"testing"

	"github.com/go-wyvern/go2wasm"
)

func TestHTTPClientTransportPolicy(t *testing.T) {
	const source = `package main
import (
    "context"
    "errors"
    "io"
    "net/http"
    "net/url"
    "strings"
    "time"
)
type transport func(*http.Request) (*http.Response, error)
func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
type body struct { io.Reader; closed *int }
func (b *body) Close() error { (*b.closed)++; return nil }
func response(req *http.Request, status int, location string, closed *int) *http.Response {
    h := make(http.Header)
    if location != "" { h.Set("Location", location) }
    return &http.Response{StatusCode: status, Header: h, Request: req, Body: &body{strings.NewReader("ok"), closed}}
}
func CheckRedirects() bool {
    calls, closed, checked := 0, 0, 0
    client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response,error) {
        calls++
        if calls == 1 {
            if r.Method != "POST" || r.URL.Path != "/start" { panic("initial request") }
            r.Body.Close()
            return response(r,302,"/done",&closed),nil
        }
        if r.Method != "GET" || r.Body != nil || r.Header.Get("Content-Type") != "" || r.Header.Get("Authorization") != "token" {
            panic("POST redirect policy")
        }
        return &http.Response{StatusCode:200,Header:make(http.Header),Request:r},nil
    }), CheckRedirect:func(r *http.Request, via []*http.Request) error {
        checked++
        if len(via)!=1 || via[0].URL.Path!="/start" || r.Response.StatusCode!=302 { panic("redirect history") }
        return nil
    }}
    req,_:=http.NewRequest("POST","https://a.test/start",strings.NewReader("payload"))
    req.Header.Set("Content-Type","text/plain")
    req.Header.Set("Authorization","token")
    resp,err:=client.Do(req)
    if err!=nil || calls!=2 || checked!=1 || closed!=1 || resp.Body==nil || req.Method!="POST" || req.Header.Get("Content-Type")!="text/plain" { return false }
    resp.Body.Close()

    calls=0
    client=&http.Client{Transport:transport(func(r *http.Request)(*http.Response,error){
        calls++
        data,_:=io.ReadAll(r.Body);r.Body.Close()
        if r.Method!="POST" || string(data)!="payload" { panic("307 body replay") }
        if calls==1 { return response(r,307,"/done",&closed),nil }
        return response(r,200,"",&closed),nil
    })}
    req,_=http.NewRequest("POST","https://a.test/start",strings.NewReader("payload"))
    resp,err=client.Do(req)
    if err!=nil || calls!=2 { return false };resp.Body.Close()

    calls=0
    client=&http.Client{Transport:transport(func(r *http.Request)(*http.Response,error){
        calls++
        if calls>1 && (r.Header.Get("Authorization")!="" || r.Header.Get("Cookie")!="") { panic("sensitive redirect header") }
        if calls==1 { return response(r,302,"https://b.test/hop",&closed),nil }
        if calls==2 { return response(r,302,"http://a.test/done",&closed),nil }
        if r.Header.Get("Referer")!="" || r.Header.Get("X-Test")!="kept" { panic("redirect metadata") }
        return response(r,200,"",&closed),nil
    })}
    req,_=http.NewRequest("GET","https://a.test/start",nil)
    req.Header.Set("Authorization","token");req.Header.Set("Cookie","manual=yes");req.Header.Set("X-Test","kept")
    resp,err=client.Do(req)
    if err!=nil || calls!=3 { return false };resp.Body.Close()
    return true
}
func CheckRedirectErrors() bool {
    calls,closed:=0,0
    client:=&http.Client{Transport:transport(func(r *http.Request)(*http.Response,error){calls++;return response(r,302,"/again",&closed),nil}),CheckRedirect:func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}}
    resp,err:=client.Get("https://a.test/start")
    if err!=nil || calls!=1 || closed!=0 || resp.StatusCode!=302 { return false }
    resp.Body.Close()
    rejected:=errors.New("rejected")
    client.CheckRedirect=func(*http.Request,[]*http.Request)error{return rejected}
    resp,err=client.Get("https://a.test/start")
    var ue *url.Error
    if resp==nil || !errors.Is(err,rejected) || !errors.As(err,&ue) || closed!=2 { return false }
    client.CheckRedirect=nil
    _,err=client.Get("https://a.test/start")
    return err!=nil && calls==12
}
type jar struct { saved []*http.Cookie }
func (j *jar) Cookies(u *url.URL) []*http.Cookie { return j.saved }
func (j *jar) SetCookies(u *url.URL, c []*http.Cookie) { j.saved=c }
func CheckCookiesAndDefault() bool {
    j:=&jar{saved:[]*http.Cookie{{Name:"session",Value:"first"}}}
    calls,closed:=0,0
    client:=&http.Client{Jar:j,Transport:transport(func(r *http.Request)(*http.Response,error){
        calls++
        cookie,err:=r.Cookie("session")
        if err!=nil || cookie.Value!="first" { panic("jar cookies") }
        resp:=response(r,200,"",&closed);resp.Header.Set("Set-Cookie","session=second; Path=/");return resp,nil
    })}
    resp,err:=client.Get("https://a.test/start")
    if err!=nil || calls!=1 || len(j.saved)!=1 || j.saved[0].Value!="second" { return false };resp.Body.Close()
    _,err=http.Get("https://user:secret@a.test/")
    if !errors.Is(err,errors.ErrUnsupported) || strings.Contains(err.Error(),"secret") { return false }
    original:=http.DefaultTransport
    defer func(){http.DefaultTransport=original}()
    http.DefaultTransport=transport(func(r *http.Request)(*http.Response,error){return response(r,204,"",&closed),nil})
    resp,err=http.Head("https://a.test/")
    if err!=nil || resp.StatusCode!=204 { return false };resp.Body.Close()
    return true
}
func CheckTimeout() bool {
    client:=&http.Client{Timeout:time.Millisecond,Transport:transport(func(r *http.Request)(*http.Response,error){
        if r.Cancel==nil { panic("missing legacy cancellation") }
        <-r.Context().Done()
        return nil,r.Context().Err()
    })}
    _,err:=client.Get("https://a.test/")
    var ue *url.Error
    return errors.Is(err,context.DeadlineExceeded) && errors.As(err,&ue) && ue.Timeout()
}
`
	e := go2wasm.New()
	module, err := e.Compile("client.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"CheckRedirects", "CheckRedirectErrors", "CheckCookiesAndDefault", "CheckTimeout"} {
		t.Run(entry, func(t *testing.T) {
			got, err := e.Call(t.Context(), module, entry)
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("%s = %v, %v", entry, got, err)
			}
		})
	}
}
