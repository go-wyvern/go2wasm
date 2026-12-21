# Portable standard library work

The bundled sources are selected from Go 1.26.0 by `internal/stdlib/gen.go`.
The additions use upstream software implementations for the public-key,
ML-KEM, HPKE, RSA, X.509 and TLS packages. They do not introduce alternative
cryptographic algorithms. The software big-number implementation supports
both the default Go `int32` model and the optional `int64`/pointer32 model.

The portable target does not provide a validated FIPS module. `crypto/fips140`
reports disabled operation and rejects a requested FIPS mode. Host entropy
remains mandatory for normal cryptographic randomness. The upstream
`testing/cryptotest` override reaches explicit readers, implicit key generation
and random GCM nonces, and is reset by test cleanup.

Two optional caches decline caching: FIPS key conversions and parsed TLS
certificates. Recomputing preserves their result and avoids retaining secret
or certificate objects through a cache. Network connections use the existing
instance-local loopback implementation or caller-supplied `net.Conn` values.
The default HTTP transport still requires an application transport. OS process
creation and converting virtual files into listeners return explicit
unsupported-operation errors.

`net/http/pprof` uses the supported cooperative runtime profiles and trace
annotations. CPU sampling and binary profiles unavailable from that runtime
return errors, including HTTP errors, instead of an empty successful download.

## Weak pointers

Weak values hold a normal GC reference to an identity record. The record's
target and registry link are complemented addresses, so neither acts as a
strong reference. Collection removes unused records and clears unreachable
targets before finalizer marking. A held record keeps its identity after its
target dies; resurrection creates a new identity. The implementation works
with interior pointers and shared Host/Guest heaps.

Reserved prefix word 40 contains the optional registry and capability bits.
New weak operations reject a legacy runtime without weak collector support.
Existing module imports remain unchanged.

## Synctest bubbles

Bubble ownership is appended to the task record after the existing 64-byte
layout. Channel ownership uses the existing four-byte header padding. This
preserves existing field offsets. A bubble has its own clock, initially
2000-01-01 UTC, and timer queue. Timer infrastructure does not count as a user
goroutine for `Wait`; deadlines advance only when every user goroutine is
durably blocked. Explicit wall-clock mode does not enter a bubble's clock.

Channels and timers enforce bubble association. Mutex and RWMutex wait
channels remain unbubbled and do not qualify as durable waits. Heap WaitGroups
track association, while Cond waits and associated WaitGroup waits are durable.
Finalizers and cleanup callbacks run outside bubbles. The callback's testing T
runs context cancellation and cleanup inside its bubble, and rejects Run,
Parallel and Deadline there. Bubble completion waits for its goroutines and
rejects a deadlock after the root exits.

## Functional evidence

The focused tests under `internal/stdlib` cover:

- RFC 8032 Ed25519 known answers and invalid-signature rejection.
- Native Go curve encodings, ECDH shared secrets and deterministic ECDSA
  signatures for the supported curves.
- Native Go ML-KEM-768/1024 results, decapsulation and invalid-input handling.
- Native Go HPKE ciphertext fixtures for AES-128-GCM, AES-256-GCM and
  ChaCha20-Poly1305, plus sender/recipient round trips.
- CGI request parsing, FastCGI request/response records and SMTP command/data
  exchanges over caller-owned pipes.
- Weak collection, finalization, resurrection, automatic GC and Guest unload.
- Bubble clocks, timers, Wait, synchronization, association restrictions,
  concurrent bubbles, cleanup and deadlock rejection.

These tests exercise both integer models. The TLS fixture also exercises TLS
1.2/1.3 handshakes, bidirectional application records and certificate rejection;
any failing TLS case remains a regression to resolve before declaring this
work complete.

Regenerate the native interoperability fixtures with:

```sh
GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/testdata/generate.go
```

The benchmark's package audit checks blank imports and initialization. It does
not establish complete API or behavioral compatibility by itself. Use its
unchanged corpus together with the functional tests above.
