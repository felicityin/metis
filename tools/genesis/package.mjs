import { globSync } from "node:fs";

export function generatedGenesisFiles(directory) {
  return [
    "commitments.json",
    "execution.l2state",
    ...globSync("0x*.bin", { cwd: directory }).sort(),
  ];
}

export function freshNetworkFiles(directory) {
  return ["manifest.json", "authority.json", "evidence.json", ...generatedGenesisFiles(directory)];
}
