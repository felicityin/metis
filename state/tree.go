package state

import (
	"bytes"
	"errors"
	"maps"
	"slices"

	"github.com/metisl2/metis/protocol"
)

const (
	depth              = 256
	siblingBitmapBytes = depth / 8
	digestBytes        = len(digest{})
)

type node struct {
	children  [2]*node
	hash      digest
	data      []byte
	value     *Reward
	namespace uint16
}

// Tree holds one development-profile state root. Copy a constructed Tree to fork
// its state; subsequent writes share only immutable nodes with the parent.
type Tree struct {
	access, allowed accessSet
	fault           error
	network         protocol.NetworkInstanceID
	empty           [depth + 1]digest
	root            *node
}

func New(network protocol.NetworkInstanceID) *Tree {
	t := &Tree{network: network}
	t.empty[0] = hash(emptyDomain, network[:])
	for h := 1; h <= depth; h++ {
		v := t.empty[h-1]
		t.empty[h] = hash(nodeDomain, v[:], v[:])
	}
	return t
}
func (t *Tree) digest(n *node, height int) digest {
	if n == nil {
		return t.empty[height]
	}
	return n.hash
}
func (t *Tree) Root() ConsensusStateRoot { return ConsensusStateRoot(t.digest(t.root, depth)) }
func branch(key digest, level int) byte  { return (key[level/8] >> (7 - level%8)) & 1 }
func child(n *node, b byte) *node {
	if n == nil {
		return nil
	}
	return n.children[b]
}
func (t *Tree) leafAt(p digest) *node {
	t.touch(p)
	n := t.root
	for i := 0; i < depth && n != nil; i++ {
		n = child(n, branch(p, i))
	}
	return n
}
func (t *Tree) rewardAt(p digest, k Kind) *Reward {
	n := t.leafAt(p)
	if n == nil {
		return nil
	}
	if n.value != nil {
		return n.value
	}
	if len(n.data) != rewardValueBytes {
		t.fault = errors.New("missing reward preimage")
		return nil
	}
	v, err := decodeReward(n.data)
	if err != nil || leaf(p, k, v) != n.hash {
		t.fault = errors.New("incorrect reward preimage")
		return nil
	}
	return &v
}
func (t *Tree) Get(k RewardKey) (Reward, bool, error) {
	p, err := k.Path(t.network)
	if err != nil {
		return Reward{}, false, err
	}
	v := t.rewardAt(p, k.Kind)
	if t.fault != nil {
		return Reward{}, false, t.fault
	}
	if v == nil {
		return Reward{}, false, nil
	}
	return *v, true, nil
}

type change struct {
	path  digest
	kind  Kind
	value *Reward
	typed *node
}

func (t *Tree) write(n *node, changes []change, level int) *node {
	if len(changes) == 0 {
		return n
	}
	if level == depth {
		c := changes[0]
		if c.typed != nil {
			return c.typed
		}
		if c.value == nil {
			return nil
		}
		return &node{hash: leaf(c.path, c.kind, *c.value), value: c.value, namespace: uint16(c.kind)}
	}
	split := 0
	for split < len(changes) && branch(changes[split].path, level) == 0 {
		split++
	}
	left := t.write(child(n, 0), changes[:split], level+1)
	right := t.write(child(n, 1), changes[split:], level+1)
	if left == nil && right == nil {
		return nil
	}
	leftHash, rightHash := t.digest(left, depth-level-1), t.digest(right, depth-level-1)
	return &node{children: [2]*node{left, right}, hash: hash(nodeDomain, leftHash[:], rightHash[:])}
}

// Put installs an authenticated input record when constructing a tree.
func (t *Tree) Put(k RewardKey, v Reward) error {
	p, err := k.Path(t.network)
	if err != nil {
		return err
	}
	if v.Total.Lt(&v.Reserved) {
		return errors.New("reserved exceeds total")
	}
	t.root = t.write(t.root, []change{{path: p, kind: k.Kind, value: &v}}, 0)
	return nil
}

// Apply settles in business order. No tree writes occur until every operation succeeds.
func (t *Tree) Apply(ops []Operation) error {
	if len(ops) == 0 {
		return errors.New("empty reward batch")
	}
	pending := make(map[RewardKey]change)
	for _, o := range ops {
		c, ok := pending[o.Key]
		if !ok {
			p, err := o.Key.Path(t.network)
			if err != nil {
				return err
			}
			c = change{path: p, kind: o.Key.Kind, value: t.rewardAt(p, o.Key.Kind)}
		}
		if t.fault != nil {
			return t.fault
		}
		next, err := o.apply(c.value)
		if err != nil {
			return err
		}
		if o.Action != Read {
			pending[o.Key] = change{path: c.path, kind: c.kind, value: next}
		}
	}
	changes := make([]change, 0, len(pending))
	for _, c := range pending {
		changes = append(changes, c)
	}
	slices.SortFunc(changes, func(a, b change) int { return bytes.Compare(a.path[:], b.path[:]) })
	t.root = t.write(t.root, changes, 0)
	return nil
}
func record(v *Reward) []byte {
	if v == nil {
		return []byte{0}
	}
	return append([]byte{1}, v.bytes()...)
}
func readRecord(proof []byte) (*Reward, []byte, error) {
	if len(proof) > 0 && proof[0] == 0 {
		return nil, proof[1:], nil
	}
	const recordBytes = 1 + rewardValueBytes
	if len(proof) < recordBytes || proof[0] != 1 {
		return nil, nil, errors.New("invalid reward record")
	}
	v, err := decodeReward(proof[1:recordBytes])
	return &v, proof[recordBytes:], err
}

type bitmap struct {
	bits, helpers []byte
	count         int
}

func (b *bitmap) add(n *node) {
	i := b.count
	b.count++
	if i%8 == 0 {
		b.bits = append(b.bits, 0)
	}
	if n != nil {
		b.bits[i/8] |= 1 << (i % 8)
		b.helpers = append(b.helpers, n.hash[:]...)
	}
}
func (t *Tree) Single(k RewardKey) ([]byte, error) {
	p, err := k.Path(t.network)
	if err != nil {
		return nil, err
	}
	v := t.rewardAt(p, k.Kind)
	if t.fault != nil {
		return nil, t.fault
	}
	return append(record(v), t.SiblingProof(p)...), nil
}

// SiblingProof returns the canonical bitmap and non-default sibling hashes for an authenticated path.
func (t *Tree) SiblingProof(p protocol.Hash) []byte {
	var siblings [depth]*node
	n := t.root
	for i := range depth {
		b := branch(p, i)
		siblings[depth-i-1] = child(n, 1-b)
		n = child(n, b)
	}
	var proof bitmap
	for _, s := range siblings {
		proof.add(s)
	}
	return append(proof.bits, proof.helpers...)
}

// VerifySingle authenticates the record (nil denotes absence) using only the supplied context.
func VerifySingle(network protocol.NetworkInstanceID, root ConsensusStateRoot, k RewardKey, proof []byte) (*Reward, error) {
	p, err := k.Path(network)
	if err != nil {
		return nil, err
	}
	v, buf, err := readRecord(proof)
	if err != nil {
		return nil, err
	}
	if len(buf) < siblingBitmapBytes {
		return nil, errors.New("missing sibling bitmap")
	}
	bits, helpers := buf[:siblingBitmapBytes], buf[siblingBitmapBytes:]
	t := New(network)
	cur := t.empty[0]
	if v != nil {
		cur = leaf(p, k.Kind, *v)
	}
	for h := range depth {
		sibling := t.empty[h]
		if bits[h/8]&(1<<(h%8)) != 0 {
			if len(helpers) < digestBytes {
				return nil, errors.New("missing sibling")
			}
			sibling = digest(helpers[:digestBytes])
			helpers = helpers[digestBytes:]
			if sibling == t.empty[h] {
				return nil, errors.New("redundant default sibling")
			}
		}
		left, right := cur, sibling
		if branch(p, depth-1-h) == 1 {
			left, right = right, left
		}
		cur = hash(nodeDomain, left[:], right[:])
	}
	if len(helpers) != 0 || ConsensusStateRoot(cur) != root {
		return nil, errors.New("invalid proof or root")
	}
	return v, nil
}

func (t *Tree) Batch(ops []Operation) ([]byte, error) {
	if len(ops) == 0 {
		return nil, errors.New("empty reward batch")
	}
	kinds := make(map[digest]Kind, len(ops))
	for _, o := range ops {
		p, err := o.Key.Path(t.network)
		if err != nil {
			return nil, err
		}
		kinds[p] = o.Key.Kind
	}
	paths := slices.SortedFunc(maps.Keys(kinds), func(a, b digest) int { return bytes.Compare(a[:], b[:]) })
	var buf []byte
	for _, p := range paths {
		buf = append(buf, p[:]...)
		v := t.rewardAt(p, kinds[p])
		if t.fault != nil {
			return nil, t.fault
		}
		buf = append(buf, record(v)...)
	}
	var proof bitmap
	var visit func(*node, []digest, int)
	visit = func(n *node, keys []digest, level int) {
		if len(keys) == 0 {
			proof.add(n)
			return
		}
		if level == depth {
			return
		}
		split := 0
		for split < len(keys) && branch(keys[split], level) == 0 {
			split++
		}
		visit(child(n, 0), keys[:split], level+1)
		visit(child(n, 1), keys[split:], level+1)
	}
	visit(t.root, paths, 0)
	return bytes.Join([][]byte{buf, proof.bits, proof.helpers}, nil), nil
}

// PutTypedValue installs a typed SSZ commitment in the same tree as reward leaves.
// The development schema reserves namespaces 1 and 2 for indexed reward records.
func (t *Tree) PutTypedValue(namespace uint16, key []byte, valueRoot protocol.Hash) (protocol.Hash, error) {
	if namespace <= uint16(SequencerRewardClaimable) {
		return digest{}, errors.New("reserved reward namespace")
	}
	path := hash(keyDomain, t.network[:], le16(namespace), key)
	t.touch(path)
	if t.fault != nil {
		return digest{}, t.fault
	}
	leaf := hash(leafDomain, path[:], le16(namespace), le16(1), valueRoot[:])
	t.root = t.write(t.root, []change{{path: path, typed: &node{hash: leaf}}}, 0)
	return path, nil
}

// PutLedgerValue installs a typed leaf with its authenticated SSZ preimage for payment processing.
func (t *Tree) PutLedgerValue(namespace uint16, key []byte, root protocol.Hash, data []byte) (protocol.Hash, error) {
	path, err := t.PutTypedValue(namespace, key, root)
	if err == nil {
		item := t.leafAt(path)
		item.data, item.namespace = data, namespace
	}
	return path, err
}

func (t *Tree) removeTyped(namespace uint16, key []byte) {
	path := hash(keyDomain, t.network[:], le16(namespace), key)
	t.touch(path)
	t.root = t.write(t.root, []change{{path: path}}, 0)
}
