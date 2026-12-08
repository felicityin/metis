// Find a complete partition of the ordered manifest using actual publication events.
export function publicationCover(hashes, publications) {
  const starts = new Map();
  for (const event of publications) {
    const { blobOffset, versionedHashes } = event.args;
    if (
      !versionedHashes.length ||
      !versionedHashes.every((hash, i) => hash === hashes[blobOffset + i])
    )
      continue;
    const ranges = starts.get(blobOffset) ?? [];
    ranges.push(event);
    starts.set(blobOffset, ranges);
  }
  const previous = new Map([[0, null]]);
  for (let i = 0; i < hashes.length; i++) {
    if (!previous.has(i)) continue;
    for (const event of starts.get(i) ?? []) {
      const end = i + event.args.versionedHashes.length;
      if (!previous.has(end)) previous.set(end, event);
    }
  }
  if (!previous.has(hashes.length)) return;
  const path = [];
  for (let end = hashes.length; end > 0;) {
    const event = previous.get(end);
    path.push(event);
    end = event.args.blobOffset;
  }
  return path.reverse();
}

// The first slot by which the publications cover the manifest: a proof reads them in the L1 state of its
// history checkpoint, so the checkpoint cannot be older. `slots[i]` is the slot of `publications[i]`.
export function coveredAtSlot(hashes, publications, slots) {
  const order = publications
    .map((_, i) => i)
    .sort((a, b) => (slots[a] < slots[b] ? -1 : slots[a] > slots[b] ? 1 : 0));
  for (let n = 1; n <= order.length; n++) {
    const last = slots[order[n - 1]];
    if (n < order.length && slots[order[n]] === last) continue;
    if (
      publicationCover(
        hashes,
        order.slice(0, n).map((i) => publications[i]),
      )
    )
      return last;
  }
}
