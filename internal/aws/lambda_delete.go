package aws

import (
	"context"
	"log"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Deleting a function, or one version of one: marked first, its containers
// and code next, the record last, all before the answer.
//
// The containers went first and nothing recorded that they were going, so a
// --persist Nimbus killed 0.05 to 0.2 s after the request came back with a
// function reading Active and no container, and sometimes a version's
// container still up (measured 2026-12-12). The mark is what a restart
// finishes from. Azure's delete.go has the same rule.

// deleteLambda deletes a function with everything published from it, or one
// version, by ARN.
func (s *Server) deleteLambda(arn string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s.store.MarkDeleting(arn)
	_, end, _ := s.deletes.Begin(ctx, arn)
	defer end()
	if !s.store.Exists(arn) || s.store.Wanted(arn) {
		return // another delete took it, and it may have been made again
	}
	// With Docker down the delete goes ahead: there is nothing to remove.
	_ = s.teardownLambda(ctx, arn)
	_, _ = s.store.Delete(arn)
}

// teardownLambda removes the containers and the code of a function and its
// versions. Neither is a store resource, so the cascade that takes the
// records cannot reach them. The error is Docker's, when it cannot be asked.
func (s *Server) teardownLambda(ctx context.Context, arn string) error {
	var failed error
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return isLambdaCode(r) && (strings.EqualFold(r.ID, arn) || strings.EqualFold(r.ParentID, arn))
	}) {
		if err := s.lambda.Delete(ctx, r.ID); err != nil {
			failed = err
		}
		s.lambda.RemoveCode(r.ID)
	}
	return failed
}

// isLambdaCode reports a function or a published version: what can have a
// container and a code directory.
func isLambdaCode(r *core.Resource) bool {
	return r.Cloud == "aws" && (r.Type == typeLambdaFunction || r.Type == typeLambdaVersion)
}

// finishInterruptedLambdaDeletes finishes what a --persist stop cut short.
// With Docker down the record stays, so a later restart can.
func (s *Server) finishInterruptedLambdaDeletes(ctx context.Context) {
	for _, r := range s.store.List(func(r *core.Resource) bool { return isLambdaCode(r) && r.Deleting }) {
		if err := s.teardownLambda(ctx, r.ID); err != nil {
			log.Printf("nimbus: function %s was being deleted when Nimbus stopped, and cannot be finished: %v", r.Name, err)
			continue
		}
		_, _ = s.store.Delete(r.ID)
	}
}
