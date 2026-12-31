package topology

import (
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/manprint/pglens/internal/clock"
	"github.com/manprint/pglens/internal/pgtype"
)

// Observation represents one instance's topology state at a moment in time.
// Timestamp is when the envelope carrying it was sent. A repeat of that envelope
// carries the same Timestamp, which is how the engine tells a retry from a new
// cycle. The engine times an orphan episode with it only against the sent times
// of the same instance's earlier observations, which share one agent clock. It
// never compares it with the server's clock, since agent clocks drift.
type Observation struct {
	InstanceID pgtype.InstanceID
	ClusterID  pgtype.ClusterID
	Role       pgtype.Role
	// PriorRole is the role the store holds for the instance before this
	// observation: empty, or "unknown", when it holds none. The engine reads it
	// only on a first sighting, the one case where its own state has nothing to
	// compare with (after a server restart, or an eviction).
	PriorRole pgtype.Role
	Timestamp time.Time
	Edges     []Edge
	// Replayed marks an observation of the past, read back from the agent's
	// buffer after an outage. It brings the role changes the server missed, in
	// their order, but it does not say what the instance is now.
	Replayed bool
}

// knownRole reports whether a stored role says anything about the instance.
func knownRole(r pgtype.Role) bool {
	return r != "" && r != pgtype.RoleUnknown
}

// Edge describes a replication connection from one instance to another.
type Edge struct {
	From       pgtype.InstanceID
	To         pgtype.InstanceID
	Type       string // "streaming"
	SyncState  string // "sync", "async", ""
	Confidence string // "high", "low"
}

// EventType describes the kind of topology change.
type EventType string

const (
	EventFailoverDetected   EventType = "failover_detected"
	EventRoleChange         EventType = "role_change"
	EventSplitBrainDetected EventType = "split_brain_detected"
	EventOrphanStandby      EventType = "orphan_standby"
)

// Event is emitted when a topology transition occurs.
type Event struct {
	Type       EventType
	Timestamp  time.Time
	InstanceID pgtype.InstanceID
	ClusterID  pgtype.ClusterID
	Payload    map[string]any // old_primary, new_primary, etc.
}

// instanceState tracks the last seen state of an instance.
type instanceState struct {
	role           pgtype.Role
	clusterID      pgtype.ClusterID
	timestamp      time.Time
	liveAt         time.Time            // last observation that was not replayed
	lastObs        Observation          // the observation applied last; a repeat of it is ignored
	quietCycles    int                  // observations without orphan evidence since the last of it
	orphanAt       time.Time            // when the standby's upstream became unresolvable
	orphanSeenAt   time.Time            // last observation that found the upstream unresolvable
	orphanSeenSent time.Time            // sent time of that observation, on the agent's clock
	orphanedAt     time.Time            // when orphan_standby was last emitted for this standby
	edgeSeenAt     map[string]time.Time // per-edge last-seen time (key = "to_instance_id")
}

// Engine detects topology changes in a cluster and emits events.
type Engine struct {
	mu               sync.RWMutex
	clock            clock.Clock
	instances        map[pgtype.InstanceID]*instanceState                // per instance
	clusterInstances map[pgtype.ClusterID]map[pgtype.InstanceID]struct{} // instances per cluster, so the split-brain check scans one cluster
	lastPrimary      map[pgtype.ClusterID]*lastPrimaryInfo               // track recent primary per cluster
	lastFailoverTime map[pgtype.ClusterID]time.Time                      // track last failover time per cluster
	lastSplitBrain   map[pgtype.ClusterID]time.Time                      // last split_brain_detected emission per cluster
	failoverWindow   time.Duration
	orphanWindow     time.Duration
	splitBrainWindow time.Duration
}

// lastPrimaryInfo tracks the most recent primary in a cluster for failover detection.
type lastPrimaryInfo struct {
	instanceID pgtype.InstanceID
	timestamp  time.Time // when we last saw it as primary
}

// NewEngine creates a topology engine with injectable clock.
func NewEngine(clk clock.Clock) *Engine {
	if clk == nil {
		clk = clock.System()
	}
	return &Engine{
		clock:            clk,
		instances:        make(map[pgtype.InstanceID]*instanceState),
		clusterInstances: make(map[pgtype.ClusterID]map[pgtype.InstanceID]struct{}),
		lastPrimary:      make(map[pgtype.ClusterID]*lastPrimaryInfo),
		lastFailoverTime: make(map[pgtype.ClusterID]time.Time),
		lastSplitBrain:   make(map[pgtype.ClusterID]time.Time),
		failoverWindow:   120 * time.Second,
		orphanWindow:     60 * time.Second,
		splitBrainWindow: 60 * time.Second,
	}
}

// Apply processes one instance observation and returns the events emitted.
func (e *Engine) Apply(obs Observation) []Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.apply(obs)
}

// ApplyUndoable is Apply, and also returns the function that reverts the state
// it changed. The revert changes only the state that still holds what Apply
// wrote, so it never discards a later observation of the instance or cluster.
func (e *Engine) ApplyUndoable(obs Observation) ([]Event, func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	before := e.mark(obs.InstanceID, obs.ClusterID)
	events := e.apply(obs)
	written := e.mark(obs.InstanceID, obs.ClusterID)
	return events, func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.revert(obs.InstanceID, obs.ClusterID, before, written)
	}
}

// topoMark is the state Apply can change for one instance and its cluster.
type topoMark struct {
	inst       *instanceState // nil when the instance is not tracked
	state      instanceState  // a copy of *inst
	lastPrim   *lastPrimaryInfo
	failover   timeMark
	splitBrain timeMark
}

// timeMark is a per-cluster time and whether the cluster has one.
type timeMark struct {
	t  time.Time
	ok bool
}

// mark reads the state Apply can change for an instance and its cluster. The
// caller holds e.mu.
func (e *Engine) mark(instanceID pgtype.InstanceID, clusterID pgtype.ClusterID) topoMark {
	var m topoMark
	if inst, ok := e.instances[instanceID]; ok {
		m.inst = inst
		m.state = cloneInstanceState(*inst)
	}
	m.lastPrim = e.lastPrimary[clusterID]
	if t, ok := e.lastFailoverTime[clusterID]; ok {
		m.failover = timeMark{t: t, ok: true}
	}
	if t, ok := e.lastSplitBrain[clusterID]; ok {
		m.splitBrain = timeMark{t: t, ok: true}
	}
	return m
}

// revert puts back the state Apply changed, piece by piece, where each piece
// still holds what Apply wrote. The caller holds e.mu.
func (e *Engine) revert(instanceID pgtype.InstanceID, clusterID pgtype.ClusterID, before, written topoMark) {
	if live, ok := e.instances[instanceID]; ok && live == written.inst && sameInstanceState(*live, written.state) {
		// The cluster index follows the instance, so it is put back with it. An
		// instance left in the index without its state would be read as nil by
		// the split-brain check.
		if members := e.clusterInstances[written.state.clusterID]; members != nil {
			delete(members, instanceID)
			if len(members) == 0 {
				delete(e.clusterInstances, written.state.clusterID)
			}
		}
		if before.inst == nil {
			delete(e.instances, instanceID)
		} else {
			*live = before.state
			if e.clusterInstances[before.state.clusterID] == nil {
				e.clusterInstances[before.state.clusterID] = make(map[pgtype.InstanceID]struct{})
			}
			e.clusterInstances[before.state.clusterID][instanceID] = struct{}{}
		}
	}
	if e.lastPrimary[clusterID] == written.lastPrim {
		if before.lastPrim == nil {
			delete(e.lastPrimary, clusterID)
		} else {
			e.lastPrimary[clusterID] = before.lastPrim
		}
	}
	revertTime(e.lastFailoverTime, clusterID, before.failover, written.failover)
	revertTime(e.lastSplitBrain, clusterID, before.splitBrain, written.splitBrain)
}

// revertTime puts back a per-cluster time unless it no longer holds what was
// written.
func revertTime(m map[pgtype.ClusterID]time.Time, clusterID pgtype.ClusterID, before, written timeMark) {
	cur, ok := m[clusterID]
	if ok != written.ok || (ok && !cur.Equal(written.t)) {
		return
	}
	if before.ok {
		m[clusterID] = before.t
	} else {
		delete(m, clusterID)
	}
}

func cloneInstanceState(s instanceState) instanceState {
	s.edgeSeenAt = maps.Clone(s.edgeSeenAt)
	return s
}

func sameInstanceState(a, b instanceState) bool {
	return a.role == b.role && a.clusterID == b.clusterID &&
		a.timestamp.Equal(b.timestamp) && a.liveAt.Equal(b.liveAt) && a.orphanAt.Equal(b.orphanAt) && a.orphanedAt.Equal(b.orphanedAt) &&
		a.quietCycles == b.quietCycles && a.orphanSeenAt.Equal(b.orphanSeenAt) && a.orphanSeenSent.Equal(b.orphanSeenSent) &&
		sameObservation(a.lastObs, b.lastObs) &&
		maps.EqualFunc(a.edgeSeenAt, b.edgeSeenAt, func(x, y time.Time) bool { return x.Equal(y) })
}

func sameObservation(a, b Observation) bool {
	return a.InstanceID == b.InstanceID && a.ClusterID == b.ClusterID && a.Role == b.Role &&
		a.PriorRole == b.PriorRole && a.Timestamp.Equal(b.Timestamp) && slices.Equal(a.Edges, b.Edges)
}

// apply is Apply for a caller that holds e.mu.
func (e *Engine) apply(obs Observation) []Event {
	var events []Event
	now := e.clock.Now()

	// Get or create the instance state.
	inst, exists := e.instances[obs.InstanceID]
	if !exists {
		inst = &instanceState{
			edgeSeenAt: make(map[string]time.Time),
		}
		e.instances[obs.InstanceID] = inst
	}

	// A push that is retried after a lost response, or read again from the disk
	// buffer after a restart, reaches the engine a second time with the sent time
	// and the content of the envelope it repeats. It is the same cycle, so it
	// changes nothing. A zero time identifies no envelope, so it is never taken
	// for a repeat.
	if !obs.Timestamp.IsZero() && obs.Timestamp.Equal(inst.lastObs.Timestamp) &&
		obs.Role == inst.lastObs.Role && obs.ClusterID == inst.lastObs.ClusterID &&
		slices.Equal(obs.Edges, inst.lastObs.Edges) {
		return nil
	}
	inst.lastObs = obs
	inst.lastObs.Edges = slices.Clone(obs.Edges)

	// Detect role change.
	if inst.role != obs.Role {
		// Check if this is a failover.
		if obs.Role == pgtype.RolePrimary && inst.role == pgtype.RoleStandby {
			// An instance demoted and promoted again within the window is not a
			// failover: the recent primary it would hand over from is itself.
			if lastPrim, ok := e.lastPrimary[obs.ClusterID]; ok && now.Sub(lastPrim.timestamp) < e.failoverWindow && lastPrim.instanceID != obs.InstanceID {
				// This is a failover: standby -> primary with recent prior primary
				events = append(events, Event{
					Type:       EventFailoverDetected,
					Timestamp:  now,
					InstanceID: obs.InstanceID,
					ClusterID:  obs.ClusterID,
					Payload: map[string]any{
						"old_primary": lastPrim.instanceID,
						"new_primary": obs.InstanceID,
					},
				})
				e.lastFailoverTime[obs.ClusterID] = now
			} else {
				// No recent primary or first sighting: role_change, not failover
				events = append(events, Event{
					Type:       EventRoleChange,
					Timestamp:  now,
					InstanceID: obs.InstanceID,
					ClusterID:  obs.ClusterID,
					Payload:    map[string]any{"new_role": obs.Role},
				})
			}
		} else if inst.role != "" {
			// Any other role transition (not a first sighting)
			events = append(events, Event{
				Type:       EventRoleChange,
				Timestamp:  now,
				InstanceID: obs.InstanceID,
				ClusterID:  obs.ClusterID,
				Payload:    map[string]any{"old_role": inst.role, "new_role": obs.Role},
			})
			// An unknown role hides a standby's promotion from the failover check
			// above, which needs the standby seen as standby. The promotion still
			// hands over from the recent primary, and the failover time is what
			// keeps that primary, now silent, from counting in split brain.
			if inst.role == pgtype.RoleUnknown && obs.Role == pgtype.RolePrimary {
				if lastPrim, ok := e.lastPrimary[obs.ClusterID]; ok && now.Sub(lastPrim.timestamp) < e.failoverWindow && lastPrim.instanceID != obs.InstanceID {
					e.lastFailoverTime[obs.ClusterID] = now
				}
			}
		} else if knownRole(obs.PriorRole) {
			// First sighting, but the store remembers the role the instance had
			// before the restart or eviction that emptied this engine. A sighting
			// that matches it changed nothing; any other role is a change from it.
			// It is never a failover: there is no recent primary to fail over from.
			if obs.PriorRole != obs.Role {
				events = append(events, Event{
					Type:       EventRoleChange,
					Timestamp:  now,
					InstanceID: obs.InstanceID,
					ClusterID:  obs.ClusterID,
					Payload:    map[string]any{"old_role": obs.PriorRole, "new_role": obs.Role},
				})
			}
		} else {
			// First sighting of an instance the store has no role for: a new one.
			events = append(events, Event{
				Type:       EventRoleChange,
				Timestamp:  now,
				InstanceID: obs.InstanceID,
				ClusterID:  obs.ClusterID,
				Payload:    map[string]any{"new_role": obs.Role},
			})
		}
	}

	// Update instance state. The cluster index follows the instance's cluster,
	// which a re-registered instance can change.
	if inst.clusterID != obs.ClusterID {
		delete(e.clusterInstances[inst.clusterID], obs.InstanceID)
	}
	inst.role = obs.Role
	inst.clusterID = obs.ClusterID
	inst.timestamp = now
	if !obs.Replayed {
		inst.liveAt = now
	}
	if e.clusterInstances[obs.ClusterID] == nil {
		e.clusterInstances[obs.ClusterID] = make(map[pgtype.InstanceID]struct{})
	}
	e.clusterInstances[obs.ClusterID][obs.InstanceID] = struct{}{}

	// Track most recent primary per cluster.
	if obs.Role == pgtype.RolePrimary {
		e.lastPrimary[obs.ClusterID] = &lastPrimaryInfo{
			instanceID: obs.InstanceID,
			timestamp:  now,
		}
	}

	// Process edges: mark seen edges and detect orphan standby.
	if obs.Role == pgtype.RoleStandby {
		hasResolvedEdge := false
		for _, edge := range obs.Edges {
			if edge.Confidence == "high" {
				hasResolvedEdge = true
				edgeKey := edge.To.String()
				inst.edgeSeenAt[edgeKey] = now
				inst.orphanAt = time.Time{}
				inst.orphanedAt = time.Time{}
			}
		}

		// If no high-confidence edge and we have low-confidence edges, check orphan.
		if !hasResolvedEdge && len(obs.Edges) > 0 {
			inst.quietCycles = 0
			if inst.orphanAt.IsZero() {
				inst.orphanAt = now
			}
			inst.orphanSeenAt = now
			inst.orphanSeenSent = obs.Timestamp
			if now.Sub(inst.orphanAt) >= e.orphanWindow && now.Sub(inst.orphanedAt) >= e.orphanWindow {
				// Emit orphan_standby at most once per orphanWindow, and keep
				// reporting the age of the *whole* orphan episode.
				//
				// The re-emission guard is orphanedAt, not orphanAt: without it
				// this fired on every single observation once the window had
				// passed, so a standby orphaned for an hour wrote one event per
				// scrape (240 rows at a 15s interval) — flooding the events
				// table and re-notifying the split_brain/orphan alert rules over
				// and over for one unchanged condition. Resetting orphanAt
				// instead would have thrown away the episode's start time and
				// pinned duration_seconds at ~60s forever.
				inst.orphanedAt = now
				events = append(events, Event{
					Type:       EventOrphanStandby,
					Timestamp:  now,
					InstanceID: obs.InstanceID,
					ClusterID:  obs.ClusterID,
					Payload:    map[string]any{"duration_seconds": now.Sub(inst.orphanAt).Seconds()},
				})
			}
		} else {
			// An observation without that evidence is one cycle without it. The
			// server drops an edge whose address stops resolving for a cycle or
			// two, and a single such cycle must not restart the clock. Two in a row,
			// with a whole window gone since the last evidence, mean the orphan is
			// over, so the next one is dated from its own start and not from this.
			inst.quietCycles++
			if e.orphanGapEnds(inst, now, obs.Timestamp) {
				inst.orphanAt = time.Time{}
				inst.orphanedAt = time.Time{}
			}
		}
	}

	if obs.Role == pgtype.RoleUnknown {
		// Unknown is no evidence either way: the agent reports it when its role
		// cannot be read this cycle, so it is one cycle without evidence, as an
		// edgeless observation is. Silence ends nothing: the engine cannot count
		// cycles it never observed.
		inst.quietCycles++
		if e.orphanGapEnds(inst, now, obs.Timestamp) {
			inst.orphanAt = time.Time{}
			inst.orphanedAt = time.Time{}
		}
	}

	if obs.Role == pgtype.RolePrimary {
		// Only a standby can be orphaned, so a primary ends an episode that
		// began while the instance was a standby.
		inst.orphanAt = time.Time{}
		inst.orphanedAt = time.Time{}
	}

	// Detect split-brain: 2+ primaries in one cluster, each observed since the
	// last failover, and no failover within the last 30s.
	events = append(events, e.detectSplitBrain(obs.ClusterID, now)...)

	return events
}

// orphanGapEnds reports whether an observation without evidence ends the orphan
// episode of a standby. It takes two such observations in a row, and a whole
// orphan window since the last evidence on the server's clock. When the
// observation and the last evidence both carry a sent time, the agent's clock
// must show a whole window too. A backlog drained in one burst reaches the
// server within milliseconds, so the server's clock alone would end the episode
// while the agent's own cycles were seconds apart. A sent time that steps
// backwards holds the episode open until the agent's clock has moved a window
// past the evidence. One cycle without evidence never ends the episode, at any
// push interval: an agent that alternates evidence and silence leaves exactly
// one such cycle between two evidence cycles, however far apart they are. The
// count is of observations, not of the gaps between them, so a short gap alone
// cannot end an episode. A replayed envelope is one cycle the agent ran, so a
// backlog without evidence counts one cycle per envelope.
func (e *Engine) orphanGapEnds(inst *instanceState, now, sent time.Time) bool {
	if inst.quietCycles < 2 || now.Sub(inst.orphanSeenAt) < e.orphanWindow {
		return false
	}
	if !sent.IsZero() && !inst.orphanSeenSent.IsZero() && sent.Sub(inst.orphanSeenSent) < e.orphanWindow {
		return false
	}
	return true
}

// detectSplitBrain checks for multiple primary instances in one cluster.
func (e *Engine) detectSplitBrain(clusterID pgtype.ClusterID, now time.Time) []Event {
	var events []Event
	var primaries []pgtype.InstanceID

	// A primary counts only if it was observed since the cluster's last
	// failover. The agent stops reporting an unreachable or demoted primary,
	// so its row keeps role=primary until the failover window lapses; counting
	// it would page a healthy single-primary cluster after every failover. A
	// zero lastFailover admits every primary, and the promoted standby is
	// observed at the failover instant, so it always counts.
	//
	// Nor does a replayed observation count: an old primary that comes back after
	// a failover first drains the envelopes of when it was still primary, and
	// they would put it next to the new one.
	lastFailover := e.lastFailoverTime[clusterID]
	for instID := range e.clusterInstances[clusterID] {
		if inst := e.instances[instID]; inst.role == pgtype.RolePrimary {
			// Only count primaries seen recently (within failover window)
			if now.Sub(inst.liveAt) < e.failoverWindow && !inst.liveAt.Before(lastFailover) {
				primaries = append(primaries, instID)
			}
		}
	}

	// Only emit split-brain if we have 2+ primaries
	if len(primaries) >= 2 {
		// Check if there was a recent failover to suppress transient split-brain
		if lastFailover.IsZero() || now.Sub(lastFailover) > 30*time.Second {
			// Throttled per cluster: this runs on every observation of every
			// instance, so an unresolved split brain used to write one event
			// per scrape per instance for as long as it lasted.
			if last, seen := e.lastSplitBrain[clusterID]; !seen || now.Sub(last) >= e.splitBrainWindow {
				e.lastSplitBrain[clusterID] = now
				events = append(events, Event{
					Type:      EventSplitBrainDetected,
					Timestamp: now,
					ClusterID: clusterID,
					Payload: map[string]any{
						"primary_count": len(primaries),
					},
				})
			}
		}
	} else {
		// Condition cleared: the next genuine occurrence must alert at once.
		delete(e.lastSplitBrain, clusterID)
	}

	return events
}

// Evict drops per-instance and per-cluster state whose last observation is
// older than the cutoff, and returns how many instances were removed.
//
// Nothing bounded this engine before: instances, lastPrimary,
// lastFailoverTime, lastSplitBrain and every instanceState's own edgeSeenAt
// map grew for the life of the server process and were never once pruned.
// A pglens server is long-lived and its instance set is not static — an
// instance re-registers with a fresh instance_id whenever its identity file
// is lost (a recreated container, a restored volume, a re-provisioned
// replica), so every such event permanently leaked one instanceState plus
// one edgeSeenAt entry per upstream it ever pointed at. The delta engine
// beside it has had exactly this method, called from the same place, since
// it was written; the topology engine simply never got one.
func (e *Engine) Evict(before time.Time) int {
	e.mu.Lock()
	defer e.mu.Unlock()

	// Clusters are kept alive by any instance still reporting into them, so
	// they are collected after the instance sweep rather than on their own
	// timestamps (lastFailoverTime and lastSplitBrain only advance on an
	// event, which may be far older than the cluster's last observation).
	liveClusters := make(map[pgtype.ClusterID]struct{}, len(e.instances))
	removed := 0
	for id, st := range e.instances {
		if st.timestamp.Before(before) {
			delete(e.instances, id)
			delete(e.clusterInstances[st.clusterID], id)
			removed++
			continue
		}
		liveClusters[st.clusterID] = struct{}{}
		for edge, seen := range st.edgeSeenAt {
			if seen.Before(before) {
				delete(st.edgeSeenAt, edge)
			}
		}
	}
	for cid := range e.lastPrimary {
		if _, live := liveClusters[cid]; !live {
			delete(e.lastPrimary, cid)
		}
	}
	for cid := range e.lastFailoverTime {
		if _, live := liveClusters[cid]; !live {
			delete(e.lastFailoverTime, cid)
		}
	}
	for cid := range e.lastSplitBrain {
		if _, live := liveClusters[cid]; !live {
			delete(e.lastSplitBrain, cid)
		}
	}
	for cid := range e.clusterInstances {
		if _, live := liveClusters[cid]; !live {
			delete(e.clusterInstances, cid)
		}
	}
	return removed
}

// Len reports how many instances the engine is currently tracking. Exposed so
// the pipeline's eviction can be asserted on without reaching into internals.
func (e *Engine) Len() int {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return len(e.instances)
}
