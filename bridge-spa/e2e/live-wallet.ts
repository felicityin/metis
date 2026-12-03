import { expect, type Page } from "@playwright/test";
import {
  createWalletClient,
  defineChain,
  getAddress,
  http,
  toHex,
  type Address,
  type Hash,
  type Hex,
} from "viem";
import type { LocalAccount } from "viem";

export type Sent = {
  hash: Hash;
  chainId: number;
  to: Address;
  data: Hex;
  value: bigint;
  gas: bigint;
};
const walletName = "Local acceptance wallet";

export async function connect(page: Page) {
  await page.locator("header").getByRole("button", { name: "Connect wallet" }).click();
  await page.getByRole("dialog").getByRole("button", { name: walletName }).click();
}

export async function confirm(page: Page, sent: Sent[]) {
  const start = sent.length;
  const dialog = page.getByRole("dialog");
  const next = dialog.getByRole("button", { name: "Confirm in wallet" });
  await expect(next).toBeEnabled();
  await next.click();
  await expect(async () => {
    if (await dialog.getByText("Quote changed. Review the updated transaction.").isVisible())
      await next.click();
    expect(sent.length).toBe(start + 1);
  }).toPass({ timeout: 60_000 });
  await expect(dialog).toBeHidden();
  return sent[start];
}

type WalletNetwork = { chainId: number; name: string; rpc: string };
export async function installLiveWallet(
  page: Page,
  p: { l1: WalletNetwork; l2: WalletNetwork },
  account: LocalAccount,
  site: URL,
) {
  const nets = new Map([
    [p.l1.chainId, p.l1],
    [p.l2.chainId, p.l2],
  ]);
  let chainId = p.l1.chainId;
  const sent: Sent[] = [];
  await page.exposeBinding(
    "liveWallet",
    async (
      _source,
      {
        method,
        params,
      }: {
        method: string;
        params: Record<string, string>[];
      },
    ) => {
      if (method === "eth_accounts" || method === "eth_requestAccounts") return [account.address];
      if (method === "eth_chainId") return toHex(chainId);
      if (method === "wallet_switchEthereumChain") {
        const next = Number(BigInt(params[0].chainId));
        if (!nets.has(next)) throw Error("unexpected wallet chain");
        chainId = next;
        return null;
      }
      const net = nets.get(chainId)!;
      const url = new URL(net.rpc, site).href;
      if (method === "eth_sendTransaction") {
        const tx = params[0];
        expect(BigInt(tx.chainId)).toBe(BigInt(chainId));
        expect(getAddress(tx.from)).toBe(account.address);
        const chain = defineChain({
          id: chainId,
          name: net.name,
          nativeCurrency: {
            name: net.name,
            symbol: chainId === p.l1.chainId ? "ETH" : "METIS",
            decimals: 18,
          },
          rpcUrls: { default: { http: [url] } },
        });
        const wallet = createWalletClient({ chain, account, transport: http(url) });
        const to = getAddress(tx.to),
          data = tx.data as Hex,
          value = BigInt(tx.value);
        const hash = await wallet.sendTransaction({
          to,
          data,
          value,
          type: "eip1559",
          gas: BigInt(tx.gas),
          maxFeePerGas: BigInt(tx.maxFeePerGas),
          maxPriorityFeePerGas: BigInt(tx.maxPriorityFeePerGas),
        });
        sent.push({ hash, to, data, value, chainId, gas: BigInt(tx.gas) });
        return hash;
      }
      // Wallet network checks go through the same actual RPC as the chain writes.
      if (method !== "eth_getBlockByNumber") throw Error("unexpected wallet request " + method);
      const res = await fetch(url, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ jsonrpc: "2.0", id: 1, method, params }),
      });
      const body = await res.json();
      if (body.error) throw Error(body.error.message);
      return body.result;
    },
  );
  await page.addInitScript((name) => {
    const provider = {
      request: (request: unknown) =>
        (window as unknown as { liveWallet: (r: unknown) => Promise<unknown> }).liveWallet(request),
      on: () => {},
      removeListener: () => {},
    };
    window.addEventListener("eip6963:requestProvider", () =>
      window.dispatchEvent(
        new CustomEvent("eip6963:announceProvider", {
          detail: {
            info: {
              uuid: "28458b00-7555-4ab8-8acf-71cbbf9dc3f3",
              name,
              rdns: "test.local.wallet",
              icon: "",
            },
            provider,
          },
        }),
      ),
    );
  }, walletName);
  return sent;
}
