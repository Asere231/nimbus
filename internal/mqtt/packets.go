package mqtt

import "time"

// What each packet of a connected client does.

func (c *conn) handle(first byte, body []byte) *Fault {
	r := &reader{b: body}
	kind, flags := first>>4, first&0xf
	if want := map[byte]byte{tSubscribe: 2, tUnsubscribe: 2}[kind]; kind != tPublish && flags != want {
		return fault(Malformed, "packet type %d has the flags %d", kind, flags)
	}
	switch kind {
	case tPublish:
		return c.publish(flags, r)
	case tPuback:
		return c.acknowledged(r)
	case tSubscribe:
		return c.subscribe(r)
	case tUnsubscribe:
		return c.unsubscribe(r)
	case tPingreq:
		_ = c.write(packet(tPingresp<<4, nil))
		return nil
	case tDisconnect:
		return c.goodbye(r)
	case tAuth:
		return c.renew(r)
	}
	return fault(ProtocolError, "a packet of type %d is not one to send", kind)
}

func (c *conn) goodbye(r *reader) *Fault {
	bye := &Fault{Text: "the client disconnected", Kind: "ClientInitiatedDisconnect"}
	if c.version != proto5 || len(r.b) == 0 {
		return bye
	}
	bye.Code = Reason(r.u8())
	if len(r.b) > 0 {
		p := r.properties("disconnect")
		if r.err == nil && len(p.user) > 0 {
			r.err = fault(NotSupported, "user properties on a DISCONNECT are not supported")
		}
		if r.err == nil && p.sessionExpiry != nil {
			most := c.b.policy.Settings().MaxExpiry
			c.b.mu.Lock()
			if s := c.session; s.Expiry == 0 && *p.sessionExpiry != 0 {
				r.err = fault(ProtocolError, "a session that ends with its connection cannot be kept by its DISCONNECT")
			} else if s.conn == c {
				was := s.kept()
				s.Expiry = min(time.Duration(*p.sessionExpiry)*time.Second, most)
				if was && !s.kept() {
					c.b.save(change{Of: s.ID, Gone: true})
				}
			}
			c.b.mu.Unlock()
		}
	}
	if r.err != nil {
		return r.err
	}
	return bye
}

func (c *conn) renew(r *reader) *Fault {
	if c.version != proto5 {
		return fault(ProtocolError, "AUTH is a packet of MQTT 5")
	}
	code := Reason(r.u8())
	p := r.properties("auth")
	switch {
	case r.err != nil:
		return r.err
	case len(p.user) > 0:
		return fault(NotSupported, "user properties on an AUTH are not supported")
	case code != Reauthenticate || p.authMethod == "" || p.authMethod != c.login.Method:
		return fault(ProtocolError, "an AUTH must ask to authenticate again (0x19), with the method of the CONNECT")
	}
	l := c.login
	l.Data, l.Again = p.authData, true
	who, f := c.b.policy.Authenticate(&l)
	if f == nil && !who.owns(c.client) {
		f = fault(NotAuthorized, "the new token is another client's")
	}
	if f != nil {
		f.Kind = "ClientAuthenticationError"
		return f
	}
	c.expireWith(who.Until)
	_ = c.write(packet(tAuth<<4, (&writer{}).u8(0).properties(properties{authMethod: l.Method}).b))
	return nil
}

func (c *conn) publish(flags byte, r *reader) *Fault {
	b := c.b
	m := &Message{Topic: r.text(), QoS: flags >> 1 & 3, Retain: flags&1 != 0}
	if m.QoS > 1 {
		return fault(QoSNotSupported, "quality of service %d is not supported, and the most is 1", m.QoS)
	}
	id := uint16(0)
	if m.QoS > 0 {
		if id = r.u16(); id == 0 && r.err == nil {
			return fault(ProtocolError, "a PUBLISH with the packet id 0")
		}
	}
	var p properties
	if c.version == proto5 {
		p = r.properties("publish")
	}
	if r.err != nil {
		return r.err
	}
	if p.alias != nil {
		if *p.alias == 0 || *p.alias > maxAliases {
			return fault(BadAlias, "topic alias %d is not one of 1 to %d", *p.alias, maxAliases)
		}
		if m.Topic != "" {
			c.aliases[*p.alias] = m.Topic
		} else if m.Topic = c.aliases[*p.alias]; m.Topic == "" {
			return fault(ProtocolError, "topic alias %d stands for nothing yet", *p.alias)
		}
	}
	m.Payload = append([]byte(nil), r.b...)
	m.setProperties(p, b.now())
	var no *Fault
	switch {
	case !Publishable(m.Topic):
		no = fault(BadTopic, "%q is not a topic to publish to", m.Topic)
	case p.responseTopic != "" && !ValidTopic(p.responseTopic):
		no = fault(BadTopic, "the response topic %q has a wildcard in it", p.responseTopic)
	case !b.policy.MayPublish(c.client, m.Topic):
		no = &Fault{Code: NotAuthorized, Text: c.client.Name + " may not publish to " + m.Topic, Kind: "ClientAuthorizationError"}
	default:
		if no = b.Publish(m, c.session.ID); no == nil {
			b.policy.Published(c.client, m)
		}
	}
	if no != nil {
		if m.QoS == 0 || c.version != proto5 {
			return no // there is no other way to say it
		}
		b.policy.Refused(c.session.ID, no.Text)
	}
	if m.QoS == 0 {
		return nil
	}
	w := (&writer{}).u16(id)
	if no != nil {
		w.u8(byte(no.Code)).properties(properties{why: no.Text})
	}
	_ = c.write(packet(tPuback<<4, w.b))
	return nil
}

func (c *conn) acknowledged(r *reader) *Fault {
	id := r.u16()
	code := Success
	if len(r.b) > 0 && c.version == proto5 {
		code = Reason(r.u8())
		if len(r.b) > 0 {
			if p := r.properties("ack"); len(p.user) > 0 && r.err == nil {
				return fault(NotSupported, "user properties on a PUBACK are not supported")
			}
		}
	}
	if r.err != nil {
		return r.err
	}
	if code >= 0x80 {
		return fault(code, "the client refused a message with 0x%02X, which ends its connection", byte(code))
	}
	b, s := c.b, c.session
	b.mu.Lock()
	if i := s.drop(func(i *item) bool { return i.sent && i.id == id }); i != nil && s.kept() {
		b.save(change{Of: s.ID, Done: i.N})
	}
	b.mu.Unlock()
	c.kick()
	return nil
}

func (c *conn) subscribe(r *reader) *Fault {
	b, s := c.b, c.session
	id := r.u16()
	var p properties
	if c.version == proto5 {
		if p = r.properties("subscribe"); len(p.user) > 0 && r.err == nil {
			return fault(NotSupported, "user properties on a SUBSCRIBE are not supported")
		}
	}
	type asked struct {
		sub  *subscription
		code byte
		send bool // what is retained
	}
	var list []asked
	for r.err == nil && len(r.b) > 0 {
		sub := &subscription{Filter: r.text()}
		o := r.u8()
		if r.err != nil {
			break
		}
		if len(p.subIDs) > 0 {
			sub.ID = p.subIDs[0]
		}
		sub.QoS = min(o&3, 1)
		if o&3 == 3 || o&0xC0 != 0 || o>>4&3 == 3 || c.version != proto5 && o > 2 {
			return fault(ProtocolError, "the options 0x%02X of a subscription", o)
		}
		sub.NoLocal, sub.AsWritten = o&4 != 0, o&8 != 0
		group, filter, ok := SplitShare(sub.Filter)
		if group != "" && sub.NoLocal {
			return fault(ProtocolError, "a shared subscription cannot be no-local")
		}
		a := asked{sub: sub, code: sub.QoS}
		switch {
		case !ok || !ValidFilter(filter):
			a.code = byte(BadFilter)
			b.policy.Refused(s.ID, "the filter "+sub.Filter+" is malformed")
		case !b.policy.MaySubscribe(c.client, filter):
			a.code = byte(NotAuthorized)
			b.policy.Refused(s.ID, c.client.Name+" may not subscribe to "+filter)
		default:
			b.mu.Lock()
			_, had := s.Subs[sub.Filter]
			b.mu.Unlock()
			a.send = o>>4 == 0 || o>>4 == 1 && !had // and no topic matches a filter with $share
		}
		list = append(list, a)
	}
	if r.err != nil {
		return r.err
	}
	if len(list) == 0 || id == 0 {
		return fault(ProtocolError, "a SUBSCRIBE with no filter or no packet id")
	}
	w := (&writer{}).u16(id)
	if c.version == proto5 {
		w.properties(properties{})
	}
	b.mu.Lock()
	for _, a := range list {
		if a.code < 0x80 {
			s.Subs[a.sub.Filter] = a.sub
		} else if c.version != proto5 {
			a.code = 0x80
		}
		w.u8(a.code)
	}
	if s.kept() && b.sessions[s.ID] == s {
		b.save(change{Session: s})
	}
	b.mu.Unlock()
	_ = c.write(packet(tSuback<<4, w.b))
	for _, a := range list {
		if !a.send || a.code >= 0x80 {
			continue
		}
		for _, m := range b.Retained(a.sub.Filter) {
			var ids []int
			if a.sub.ID != 0 {
				ids = []int{a.sub.ID}
			}
			var full *conn
			b.mu.Lock()
			if s.conn == c {
				full = b.put(s, m, min(m.QoS, a.sub.QoS), true, ids)
			}
			b.mu.Unlock()
			if full != nil {
				return &Fault{Code: QuotaExceeded, Text: "too many messages wait for this client", Kind: "SessionOverflow"}
			}
		}
	}
	return nil
}

func (c *conn) unsubscribe(r *reader) *Fault {
	b, s := c.b, c.session
	id := r.u16()
	w := (&writer{}).u16(id)
	if c.version == proto5 {
		r.properties("unsubscribe")
		w.properties(properties{})
	}
	n := 0
	b.mu.Lock()
	for ; r.err == nil && len(r.b) > 0; n++ {
		f := r.text()
		code := byte(NoSubscription)
		if s.Subs[f] != nil {
			code = 0
			delete(s.Subs, f)
		}
		if c.version == proto5 {
			w.u8(code)
		}
	}
	if s.kept() && b.sessions[s.ID] == s {
		b.save(change{Session: s})
	}
	b.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	if n == 0 || id == 0 {
		return fault(ProtocolError, "an UNSUBSCRIBE with no filter or no packet id")
	}
	_ = c.write(packet(tUnsuback<<4, w.b))
	return nil
}
