package azure

import (
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Deleting the last namespace closes its port a moment later, by when there
// may be another one, or one half made. Both are put in that order here and
// not hoped for.
func TestAPortClosingForOneNamespaceIsThereForTheNext(t *testing.T) {
	amqpPort, mqttPort := freeTestPort(t), freeTestPort(t)
	srv, _ := newTestServerWith(t, func(c *Config) { c.AMQPPort, c.MQTTPort = amqpPort, mqttPort })
	az := serverOf(t, srv)
	az.SetTLS(testTLS(t, az))
	defer az.closeMessaging()
	rg := sub + "/resourceGroups/rg-ports"
	mustPut(t, srv, rg, map[string]any{"location": "eastus"})
	broker := map[string]any{"topicSpacesConfiguration": map[string]any{"state": "Enabled"}}
	for _, one := range []struct {
		typ   string
		props map[string]any
		port  *tlsPort
		at    int
		keep  func(string)
	}{
		{typeServiceBus, nil, &az.amqpLn, amqpPort, az.keepAMQPPort},
		{typeEventHubs, nil, &az.amqpLn, amqpPort, az.keepAMQPPort},
		{typeEventGridNamespace, broker, &az.mqttLn, mqttPort, az.keepMQTTPort},
	} {
		open := func() bool {
			c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", one.at), time.Second)
			if err == nil {
				c.Close()
			}
			return err == nil
		}
		id := rg + "/providers/" + one.typ + "/nsport01"
		// Closed between the check of a create and its record.
		hook := az.hooks[strings.ToLower(one.typ)]
		before := hook.BeforePut
		hook.BeforePut = func(s *Server, t target, body, existing map[string]any) *armError {
			aerr := before(s, t, body, existing)
			one.port.close()
			return aerr
		}
		az.hooks[strings.ToLower(one.typ)] = hook
		mustPut(t, srv, id, map[string]any{"location": "eastus", "properties": one.props})
		hook.BeforePut = before
		az.hooks[strings.ToLower(one.typ)] = hook
		if !open() {
			t.Errorf("%s: a new namespace has no port", one.typ)
		}
		// A close that was asked for when there was none, and has its turn
		// when there is one again.
		res, err := az.store.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		az.store.Delete(id)
		one.port.mu.Lock()
		one.keep("")
		az.store.Put(&core.Resource{ID: res.ID, Name: res.Name, Type: res.Type, Cloud: res.Cloud, ParentID: res.ParentID, Body: res.Body})
		one.port.mu.Unlock()
		for end := time.Now().Add(200 * time.Millisecond); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if !open() {
				t.Errorf("%s: a late close took a port that is needed", one.typ)
				break
			}
		}
		do(t, srv, "DELETE", id, nil)
		for end := time.Now().Add(5 * time.Second); open(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the port is still open with no namespace left")
			}
		}
	}
}
