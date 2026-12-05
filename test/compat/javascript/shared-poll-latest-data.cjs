// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
"use strict";

const assert = require("node:assert/strict");
const { createHash, createHmac } = require("node:crypto");
const { once } = require("node:events");
const path = require("node:path");

assert.equal(typeof globalThis.WebSocket, "function", "Run with Node.js 22 or newer");

const [sdk, address, token] = process.argv.slice(2);
const { name } = require(path.join(sdk, "package.json"));
assert.equal(name, "centrifuge");
require(path.join(sdk, "dist", "centrifuge.js"));

const channel = "poll:sdk";
const key = "quote";
const value = (version) => ({ label: "метео".repeat(128), version });
const signature = createHmac("sha256", "test-poll")
    .update(["1", "0", "user", channel, createHash("sha256").update(key).digest("hex")].join("\0"))
    .digest("hex");

async function publish(version, data) {
    const response = await fetch(`http://${address}/api/shared_poll_publish`, {
        method: "POST",
        headers: { "content-type": "application/json", "x-api-key": "api-key" },
        body: JSON.stringify({ channel, key, version, data }),
    });
    assert.ok(response.ok, `HTTP ${response.status}`);
    const reply = await response.json();
    assert.ok(reply.result, JSON.stringify(reply));
}

async function main() {
    const clients = [];
    async function track() {
        const client = new globalThis.Centrifuge(`ws://${address}/connection/websocket`, { token, timeout: 2000 });
        clients.push(client);
        const sub = client.newSharedPollSubscription(channel, { delta: "fossil" });
        const subscribed = once(sub, "subscribed");
        sub.subscribe();
        client.connect();
        await subscribed;
        const initial = once(sub, "update");
        sub.track([{ key, version: 0 }], `1:0:${signature}`);
        const [update] = await initial;
        assert.deepEqual({ channel: update.channel, key: update.key, data: update.data, version: update.version },
            { channel, key, data: value(1), version: 1 });
        return sub;
    }

    try {
        await track();
        const warm = await track();
        let next = once(warm, "update");
        await publish(2, value(2));
        let [update] = await next;
        assert.equal(update.version, 2);
        assert.deepEqual(update.data, value(2));
        assert.equal(warm.deltaStats().numDeltaPayloads, 1);
        next = once(warm, "update");
        await publish(3, { short: true });
        [update] = await next;
        assert.equal(update.version, 3);
        assert.deepEqual(update.data, { short: true });
        assert.equal(warm.deltaStats().numDeltaPayloads, 1);
    } finally {
        for (const client of clients) client.disconnect();
    }
}

main().catch((err) => {
    console.error(err);
    process.exitCode = 1;
});
