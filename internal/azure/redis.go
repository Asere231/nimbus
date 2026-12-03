package azure

import "strings"

// Azure Cache for Redis. Modelled, not run: no Redis server listens at the
// hostName. What this makes true is that azurerm can create and read one
// without crashing.
//
// It needs the hook more than most spec types do: azurerm's read
// dereferences hostName, sslPort and both keys from listKeys without a nil
// check, so leaving them out is not a diff but a provider PANIC -- which
// kills the plugin process and every create in flight beside it.

// RedisSuffix is the DNS suffix of a cache's hostName. Real Azure's is
// redis.cache.windows.net.
const RedisSuffix = "redis.cache.nimbus.localhost"

const typeRedisCache = "Microsoft.Cache/redis"

func registerRedisHooks(s *Server) {
	s.registerHook(typeRedisCache, Hook{BeforePut: beforeRedisPut})
}

func beforeRedisPut(s *Server, t target, body, existing map[string]any) *armError {
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		props = map[string]any{}
		body["properties"] = props
	}
	// Derived, so a read never disagrees with the one before it. The
	// ports are Azure's own: 6379 plain, 6380 TLS.
	props["hostName"] = strings.ToLower(t.Name) + "." + RedisSuffix
	props["port"] = 6379
	props["sslPort"] = 6380
	return nil
}

// redisAction answers listKeys. The keys are derived from the resource ID
// rather than generated, because azurerm stores them (and the connection
// strings built from them) and compares on every refresh.
func (s *Server) redisAction(t target) (any, bool) {
	if !eq(t.Action, "listKeys") {
		return nil, false
	}
	res, err := s.store.Get(t.ID)
	if err != nil || !eq(res.Type, typeRedisCache) {
		return nil, false
	}
	return map[string]any{
		"primaryKey":   workspaceKey(res.ID, "redis-primary"),
		"secondaryKey": workspaceKey(res.ID, "redis-secondary"),
	}, true
}
