module pranjal0207/collaborative-doc-platform/api-gateway

go 1.27.5

require (
	github.com/gorilla/mux v1.8.1
	google.golang.org/grpc v1.86.0
	pranjal0207/collaborative-doc-platform/collaboration-service v0.0.0
	pranjal0207/collaborative-doc-platform/document-service v0.0.0
	pranjal0207/collaborative-doc-platform/user-service v0.0.0
)

require (
	github.com/golang-jwt/jwt/v5 v5.2.2 // indirect
	golang.org/x/net v0.65.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261221170044-6871568f69e5 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)

replace pranjal0207/collaborative-doc-platform/user-service => ../user-service

replace pranjal0207/collaborative-doc-platform/document-service => ../document-service

replace pranjal0207/collaborative-doc-platform/collaboration-service => ../collaboration-service
