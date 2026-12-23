package aws

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// One way in for every change to a bucket's objects.
//
// An upload, a copy, a finished multipart upload, a delete and a batch of
// them, an expiry and a record another service writes all come through here,
// because each of them has the same things to answer for: an event to the
// bucket's notifications is one, and a path that forgot it would be silence
// rather than an error.

// s3Cause is what made a change: the event it is, and whose request it was.
type s3Cause struct {
	event     string // as in a notification, without its "s3:"
	requestID string
	principal string
	sourceIP  string
	upload    *uploadEventData
}

// s3InternalCause is a change Nimbus makes for another service.
func (s *Server) s3InternalCause(event, service string) s3Cause {
	return s3Cause{event: event, requestID: s3RequestID(), principal: "AWS:" + service, sourceIP: service}
}

func (s *Server) causeOf(w http.ResponseWriter, r *http.Request, event string) s3Cause {
	c := s3Cause{event: event, requestID: w.Header().Get("x-amz-request-id"), sourceIP: sourceIP(r)}
	if c.requestID == "" {
		c.requestID = s3RequestID()
	}
	who := s.resolveCaller(r, "s3").Principal
	switch id := userIDOf(who); {
	case id != "":
		c.principal = "AWS:" + id
	case who.Kind == "anonymous":
		c.principal = "Anonymous"
	default:
		c.principal = "AWS:" + s.cfg.AccountID
	}
	return c
}

func s3RequestID() string { return strings.ToUpper(hexID(16)) }

// writeObject stores a new version and does what follows from it.
func (s *Server) writeObject(b *bucket, key string, data []byte, info objectInfo, cond precondition, cause s3Cause) (objectInfo, *apiError) {
	info.Lock = b.Lock.withDefault(info.Lock, time.Now())
	config := b.replication()
	if config != nil {
		s.replicating.Lock()
		defer s.replicating.Unlock()
	}
	stored, aerr := s.objects.write(b.Name, key, data, info, b.versioned(), cond)
	if aerr != nil {
		return stored, aerr
	}
	if config != nil {
		s.replicate(b, config, data, stored)
	}
	s.raise(b, stored, cause)
	return stored, nil
}

// removeObject is a delete, of the current version or a named one.
// bypass lets it take a version held in GOVERNANCE mode.
func (s *Server) removeObject(b *bucket, key, versionID string, cond precondition, bypass bool, cause s3Cause) (objectInfo, bool, *apiError) {
	config := b.replication()
	if config != nil && versionID == "" {
		s.replicating.Lock()
		defer s.replicating.Unlock()
	}
	info, done, aerr := s.objects.remove(b.Name, key, versionID, b.Versioning, cond, func(i objectInfo) *apiError {
		return locked(i, bypass, time.Now())
	})
	if aerr != nil || !done {
		return info, done, aerr
	}
	cause.event = "ObjectRemoved:Delete"
	if versionID == "" && info.DeleteMarker {
		cause.event = "ObjectRemoved:DeleteMarkerCreated"
		if config != nil {
			s.replicate(b, config, nil, info)
		}
	}
	s.raise(b, info, cause)
	return info, true, nil
}

// changeObject changes what is recorded about a version, and not its bytes.
// It is asked for under the store's lock, against the version as it then is.
func (s *Server) changeObject(b *bucket, info objectInfo, change func(*objectInfo) *apiError, cause s3Cause) *apiError {
	config := b.replication()
	if config != nil {
		s.replicating.Lock()
		defer s.replicating.Unlock()
	}
	var refused *apiError
	if !s.objects.update(b.Name, info.Key, info.VersionID, func(i *objectInfo) {
		if refused = change(i); refused == nil {
			info = *i
		}
	}) {
		return noSuchKey(b.Name, info.Key) // deleted since it was read
	}
	if refused != nil {
		return refused
	}
	if config != nil {
		s.replicateChange(b, config, info)
	}
	s.raise(b, info, cause)
	return nil
}

// nextSequencer is a number that rises with every event, so two events about
// one key can be put in order. The clock alone does not: two changes can share
// a tick.
func (s *Server) nextSequencer() string {
	s.sequencerMu.Lock()
	defer s.sequencerMu.Unlock()
	s.sequencer = max(s.sequencer+1, time.Now().UnixNano())
	return "00" + strings.ToUpper(strconv.FormatInt(s.sequencer, 16))
}
