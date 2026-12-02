// Funded local test roles shared by the deployment and proxy upgrade ceremonies.
import { mnemonicToAccount } from "viem/accounts";

const mnemonic = "test test test test test test test test test test test junk";
export const businessOwner = mnemonicToAccount(mnemonic);
export const upgradeOwner = mnemonicToAccount(mnemonic, { addressIndex: 1 });
