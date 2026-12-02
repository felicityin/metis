package protocol

// HeaderRoot is the SSZ hash_tree_root of an unsigned native block header.
type HeaderRoot Hash

// BlockIDDomain and BlockSigningDomain come from the applicable historical profile.
type BlockIDDomain Hash
type BlockSigningDomain Hash

type BlockID Hash
type SignDigest Hash

func DeriveBlockID(root HeaderRoot, domain BlockIDDomain) BlockID {
	return BlockID(hashRootWithDomain(Hash(root), Hash(domain)))
}

func DeriveSignDigest(root HeaderRoot, domain BlockSigningDomain) SignDigest {
	return SignDigest(hashRootWithDomain(Hash(root), Hash(domain)))
}
