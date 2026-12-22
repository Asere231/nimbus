package azure

import (
	"encoding/json"

	"github.com/Asere231/nimbus/internal/core"
)

// Queues and tables are one thing whichever side made them, as containers and
// shares are. Until 2026-12-19 one made by `az storage queue create`, `az
// storage table create` or an SDK was not in ARM at all: in no list, 404 by
// its ARM name, and so nothing a role could be assigned at.

const (
	typeStorageTable = "Microsoft.Storage/storageAccounts/tableServices/tables"

	kindQueue = "queue"
	kindTable = "table"
)

// registerQueueHooks and registerTableHooks: azure-mgmt-storage's queue and
// table clients take exactly 200 for a create or an update and 204 for a
// delete.
func registerQueueHooks(s *Server) {
	s.registerHook(typeStorageQueue, Hook{
		Backing:      "real",
		CreateStatus: 200,
		DeleteStatus: 204,
		AfterPut: func(s *Server, t target, body map[string]any) {
			if a := s.storage.Store().Account(accountFromContainerID(t.ID)); a != nil {
				q, _ := a.CreateQueue(t.Name, map[string]string{})
				q.SetMetadata(armMetadata(body))
				s.storage.Store().SaveQueues(a)
			}
		},
		AfterDelete: func(s *Server, t target, body map[string]any) {
			if a := s.storage.Store().Account(accountFromContainerID(t.ID)); a != nil && a.DeleteQueue(t.Name) {
				s.storage.Store().SaveQueues(a)
			}
		},
	})
}

func registerTableHooks(s *Server) {
	s.registerHook(typeStorageTable, Hook{
		Backing:      "real",
		CreateStatus: 200,
		DeleteStatus: 204,
		BeforePut: func(s *Server, t target, body, existing map[string]any) *armError {
			props, _ := body["properties"].(map[string]any)
			if props == nil {
				props = map[string]any{}
				body["properties"] = props
			}
			props["tableName"] = t.Name
			return nil
		},
		AfterPut: func(s *Server, t target, body map[string]any) {
			if a := s.storage.Store().Account(accountFromContainerID(t.ID)); a != nil {
				if _, created := a.CreateTable(t.Name); created {
					s.storage.Store().SaveTables(a)
				}
			}
		},
		AfterDelete: func(s *Server, t target, body map[string]any) {
			if a := s.storage.Store().Account(accountFromContainerID(t.ID)); a != nil && a.DeleteTable(t.Name) {
				s.storage.Store().SaveTables(a)
			}
		},
	})
}

func armMetadata(body map[string]any) map[string]string {
	props, _ := body["properties"].(map[string]any)
	meta, _ := props["metadata"].(map[string]any)
	out := map[string]string{}
	for k, v := range meta {
		out[k] = str(v)
	}
	return out
}

// mirrorDataPlaneName brings ARM's copy of a queue or a table in line with the
// data plane, which has just made it, deleted it or changed its metadata.
func (s *Server) mirrorDataPlaneName(account, kind, name, action string) {
	accounts := s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeStorageAccount) && eq(r.Name, account)
	})
	if len(accounts) == 0 {
		return
	}
	typ, parent, props := typeStorageQueue, accounts[0].ID+"/queueServices/default", map[string]any{}
	id := parent + "/queues/" + name
	if kind == kindTable {
		typ, parent = typeStorageTable, accounts[0].ID+"/tableServices/default"
		id = parent + "/tables/" + name
		props["tableName"] = name
	}
	if action == "delete" {
		_, _ = s.store.Delete(id)
		return
	}
	if action == "metadata" {
		if a := s.storage.Store().Account(account); a != nil && a.Queue(name) != nil {
			meta := a.Queue(name).Meta()
			_ = s.store.Update(id, func(body map[string]any) error {
				props, _ := body["properties"].(map[string]any)
				if props == nil {
					props = map[string]any{}
					body["properties"] = props
				}
				props["metadata"] = meta
				return nil
			})
		}
	}
	if s.store.Exists(id) {
		return
	}
	if a := s.storage.Store().Account(account); a != nil && kind == kindQueue {
		if q := a.Queue(name); q != nil && len(q.Meta()) > 0 {
			props["metadata"] = q.Meta()
		}
	}
	body, _ := json.Marshal(map[string]any{"id": id, "name": name, "type": typ, "properties": props})
	s.store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typ, Name: name, ParentID: parent, Backing: "real", Body: body})
}

// adoptNames brings the two sides together for what an older Nimbus stored on
// one of them: ARM's first, so that a name it holds is there for a consumer,
// then the data plane's.
func (s *Server) adoptNames() {
	store := s.storage.Store()
	for _, res := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeStorageQueue) || eq(r.Type, typeStorageTable) }) {
		a := store.Account(accountFromContainerID(res.ID))
		if a == nil {
			continue
		}
		if eq(res.Type, typeStorageQueue) {
			if _, made := a.CreateQueue(res.Name, map[string]string{}); made {
				store.SaveQueues(a)
			}
		} else if _, made := a.CreateTable(res.Name); made {
			store.SaveTables(a)
		}
	}
	for _, a := range store.Accounts() {
		for _, q := range a.Queues() {
			s.mirrorDataPlaneName(a.Name, kindQueue, q.Name, "create")
		}
		for _, t := range a.Tables() {
			s.mirrorDataPlaneName(a.Name, kindTable, t.Name, "create")
		}
	}
}
