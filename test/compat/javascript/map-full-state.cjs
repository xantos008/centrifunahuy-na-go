// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
"use strict";

const assert = require("node:assert/strict");
const { once } = require("node:events");
const path = require("node:path");

assert.equal(typeof globalThis.WebSocket, "function", "Run with Node.js 22 or newer");

const [sdk, address, token] = process.argv.slice(2);
const { name } = require(path.join(sdk, "package.json"));
assert.equal(name, "centrifuge");
require(path.join(sdk, "dist", "centrifuge.js"));

const channel = "maps:room";
const tags = { scope: "engineering" };
const value = (version) => ({ state: "метео".repeat(128), version });

async function update(method, payload) {
    const response = await fetch(`http://${address}/api/${method}`, {
        method: "POST",
        headers: { "content-type": "application/json", "x-api-key": "api-key" },
        body: JSON.stringify({ channel, ...payload }),
    });
    assert.ok(response.ok, `HTTP ${response.status}`);
    const reply = await response.json();
    assert.ok(reply.result, JSON.stringify(reply));
}

async function main() {
    await update("map_publish", { key: "z", data: true });
    await update("map_publish", { key: "a", data: value(1), tags });

    const client = new globalThis.Centrifuge(`ws://${address}/connection/websocket`, { token, timeout: 2000 });
    const sub = client.newSubscription(`frames:${channel}`, { delta: "fossil" });
    try {
        let next = once(sub, "publication");
        sub.subscribe();
        client.connect();
        const [initial] = await next;
        assert.deepEqual(initial.data, [["a", value(1)], ["z", true]]);

        for (const version of [2, 3]) {
            next = once(sub, "publication");
            await update("map_publish", { key: "a", data: value(version), tags });
            const [frame] = await next;
            assert.deepEqual(frame.data, [["a", value(version)], ["z", true]]);
        }

        next = once(sub, "publication");
        await update("map_remove", { key: "a" });
        const [removed] = await next;
        assert.deepEqual(removed.data, [["z", true]]);

        sub.unsubscribe();
        await update("map_publish", { key: "a", data: value(4), tags });
        next = once(sub, "publication");
        sub.subscribe();
        const [resubscribed] = await next;
        assert.deepEqual(resubscribed.data, [["a", value(4)], ["z", true]]);
    } finally {
        client.disconnect();
    }
}

main().catch((err) => {
    console.error(err);
    process.exitCode = 1;
});
