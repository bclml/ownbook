package box

import (
	"errors"

	"github.com/bclml/yourbook/src/groups"
	"github.com/bclml/yourbook/src/voice"
)

// Groups are the groups this person is in.
func (b *Box) Groups() *groups.Service { return b.groups }

// Voice is this person's calls.
func (b *Box) Voice() *voice.Service { return b.voice }

// EnterRoom joins a group's voice room, or a call if group is empty. Someone
// is in one room at a time, so this leaves the last one.
func (b *Box) EnterRoom(group, room string) error {
	b.hangUp()
	var visit *voice.Visit
	var err error
	if group == "" {
		visit, err = b.voice.EnterCall(room)
	} else {
		host, hostErr := b.groups.Host(group)
		if hostErr != nil {
			return hostErr
		}
		visit, err = b.voice.EnterGroup(host, group, room)
	}
	if err != nil {
		return err
	}
	b.mu.Lock()
	old := b.visit
	b.visit = visit
	b.mu.Unlock()
	if old != nil {
		old.Leave()
	}
	return nil
}

// Visit is the room this person is in now.
func (b *Box) Visit() (*voice.Visit, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.visit == nil {
		return nil, errors.New("you are not in a voice room")
	}
	return b.visit, nil
}

// LeaveRoom hangs up.
func (b *Box) LeaveRoom() { b.hangUp() }

func (b *Box) hangUp() {
	b.mu.Lock()
	visit := b.visit
	b.visit = nil
	b.mu.Unlock()
	if visit != nil {
		visit.Leave()
	}
}

// onCall reports that this person is talking, so a big copy should wait. On a
// slow link, such as radios between neighbours, there isn't room for both.
func (b *Box) onCall() bool {
	b.mu.Lock()
	visiting := b.visit != nil
	b.mu.Unlock()
	return visiting || b.phone.Now().Call != nil
}
