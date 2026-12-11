package proto

import "google.golang.org/grpc/codes"

// ErrCodeResultRefused is the dRPC error code (see drpcerr) that coderd sets
// on its answer to the result of a foundation build when sending the same
// result again cannot succeed. A daemon that gets it stops sending the result.
// An error without it may pass on another try, which is also how a daemon
// treats every error from a coderd that does not set the code.
//
// The code travels with the error, not in a message, so it needs no change to
// the protocol version.
const ErrCodeResultRefused = uint64(codes.FailedPrecondition)
