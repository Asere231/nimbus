package aws

import (
	"testing"

	"github.com/Asere231/nimbus/internal/core"
)

func TestWhatEachQueueHoldsNow(t *testing.T) {
	s := newTestServer(t)
	is := func(when string, want ...core.Waiting) {
		t.Helper()
		got := s.QueuesNow()
		for i := range got {
			got[i].ID = got[i].ID[len("arn:aws:sqs:us-east-1:000000000000:"):]
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %+v", when, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("%s: %+v, want %+v", when, got[i], want[i])
			}
		}
	}
	is("no queue")
	makeQueue(t, s, "dead", "")
	url := makeQueue(t, s, "q", `{"RedrivePolicy":"{\"deadLetterTargetArn\":\"arn:aws:sqs:us-east-1:000000000000:dead\",\"maxReceiveCount\":1}"}`)
	is("empty ones are there too", core.Waiting{ID: "dead"}, core.Waiting{ID: "q"})
	for _, delay := range []string{"0", "0", "0", "900"} {
		mustSQS(t, s, "SendMessage", `{"QueueUrl":"`+url+`","MessageBody":"x","DelaySeconds":`+delay+`}`)
	}
	is("one is not due yet", core.Waiting{ID: "dead"}, core.Waiting{ID: "q", Ready: 3, Held: 1})
	got := receive(t, s, url, `,"MaxNumberOfMessages":1`)
	is("one is with a consumer", core.Waiting{ID: "dead"}, core.Waiting{ID: "q", Ready: 2, Held: 2})
	mustSQS(t, s, "DeleteMessage", `{"QueueUrl":"`+url+`","ReceiptHandle":"`+str(got[0]["ReceiptHandle"])+`"}`)
	is("it is done", core.Waiting{ID: "dead"}, core.Waiting{ID: "q", Ready: 2, Held: 1})
	receive(t, s, url, `,"MaxNumberOfMessages":2,"VisibilityTimeout":0`)
	receive(t, s, url, `,"MaxNumberOfMessages":2`)
	is("both failed", core.Waiting{ID: "dead", Ready: 2}, core.Waiting{ID: "q", Held: 1})
}
