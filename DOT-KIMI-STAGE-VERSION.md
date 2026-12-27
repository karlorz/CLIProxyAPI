# Private stage: CLIProxyAPI v8.1.38-2 (proposed, unpublished)

Based on exact v8.1.38-1; build with `-X main.Version=v8.1.38-2 -X main.Commit=<final source SHA> -X main.BuildDate=<UTC>`, no tag or standard release workflow. Only native reserved-code provenance and redaction hardening; Kimi strict plugin remains default-off. Standard publisher moves `latest`, so candidate artifacts must remain private until a separately approved release path.

Reserved-code provenance: the HTTP generic/direct and WS built/raw normalized error paths recognize only the native typed, canonical guard proof; otherwise exact reserved code (including nested, duplicate, mixed case/escaped fields) becomes a fixed generic upstream error without changing raw 422 status. No message/credential/hidden content is copied. A trusted CPA itself remains the operator trust boundary. Native fixture verifies actual provider spoof HTTP/nonstream/stream and WS, plus genuine guard/healthy response.
