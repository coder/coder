package proto

import gProto "google.golang.org/protobuf/proto"

// Equal reports whether the nodes have the same contents.
func (s *Node) Equal(o *Node) (bool, error) {
	// Marshal can emit DERP map entries in different orders, making
	// unchanged peers look like updates on every coordinator snapshot.
	return gProto.Equal(s, o), nil
}
