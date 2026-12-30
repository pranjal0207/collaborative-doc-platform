# Collaborative document platform

HTTP gateway (`:8080`), user, document and collaboration services (gRPC, loopback by default),
websocket per collaboration node (`:8081`), DynamoDB, and a small Next.js editor in `web/`.

## Run locally
    docker run -p 8000:8000 amazon/dynamodb-local
    export AWS_ENDPOINT_URL=http://127.0.0.1:8000 AWS_ACCESS_KEY_ID=local AWS_SECRET_ACCESS_KEY=local
    export JWT_SECRET=$(openssl rand -hex 32)
    (cd collaboration-service && go run ./cmd/createtables)
    # then `go run .` in user-service, document-service, collaboration-service and api-gateway

## The editor
Start the services with `ALLOWED_ORIGINS=http://localhost:3000` on collaboration-service, then:

    cd web && npm install && npm run dev      # http://localhost:3000

Open it in two tabs, create two accounts, and share a document using the second account's email.
`GATEWAY_URL` (default `http://localhost:8080`) is read when Next starts or builds;
`NEXT_PUBLIC_WS_URL` overrides the websocket address (default port 8081 on the same host).
It shows where others are typing, and Ctrl/Cmd+Z undoes only your own edits.

## Several collaboration nodes
Run more than one with its own `GRPC_ADDR` and `WS_ADDR` and the same tables, then list them all:
`COLLAB_ADDR=10.0.0.5:50053,10.0.0.6:50053` for the gateway and
`NEXT_PUBLIC_WS_URL=ws://10.0.0.5:8081,ws://10.0.0.6:8081` for the editor. A lost node is skipped.

## Internal TLS
The services trust each other about who the user is. Without certificates each one listens on loopback
only; to listen elsewhere, give every service (gateway included) `INTERNAL_TLS_CERT`, `INTERNAL_TLS_KEY`
and `INTERNAL_TLS_CA`. The certificate must name the addresses it is reached at:

    openssl req -x509 -newkey rsa:2048 -nodes -days 365 -subj /CN=internal-ca -keyout ca.key -out ca.pem
    openssl req -newkey rsa:2048 -nodes -subj /CN=service -keyout key.pem -out cert.csr
    printf 'subjectAltName=IP:10.0.0.5,IP:10.0.0.6\nextendedKeyUsage=serverAuth,clientAuth\n' > cert.ext
    openssl x509 -req -in cert.csr -CA ca.pem -CAkey ca.key -CAcreateserial -days 365 -extfile cert.ext -out cert.pem

## Settings
- `JWT_SECRET` (required by gateway and user-service, 32+ characters)
- `ALLOWED_ORIGINS`: browser origins allowed to open the websocket
- `HTTP_ADDR`, `GRPC_ADDR`, `NODE_ADDR`, `WS_ADDR`, `LEASE_TTL`, `REQUEST_TIMEOUT`, `USER_ADDR`, `DOCUMENT_ADDR`, `COLLAB_ADDR`
- Ten wrong passwords for one account from one address are refused for up to a minute, per gateway.
- Tables `doc_log`, `doc_sessions`, `doc_leases`, `doc_presence` are new (`createtables` makes any that
  are missing). Enable TTL on `expires` in `doc_sessions` and `doc_presence`.

## Limits
- A document is at most 180,000 bytes (DynamoDB items stop at 400 KB).
- Every open websocket makes three reads twice a second: its session, the document and the cursors.
- The edit log is kept for as long as the document is.

## Tests
    go test ./...                      # in each module
    E2E=1 E2E_RACE=1 go test -v .      # in collaboration-service, with AWS_ENDPOINT_URL set
    npm test                           # in web: the browser's merge logic
    npm run test:browser               # in web: two users in Chrome, with AWS_ENDPOINT_URL set
