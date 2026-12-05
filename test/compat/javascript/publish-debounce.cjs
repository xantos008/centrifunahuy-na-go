// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.
"use strict";

const assert = require("node:assert/strict");
const path = require("node:path");
const { setTimeout: sleep } = require("node:timers/promises");

assert.equal(typeof globalThis.WebSocket, "function", "Run with Node.js 22 or newer");

const [sdk, encoding, endpoint, token] = process.argv.slice(2);
const { name, version } = require(path.join(sdk, "package.json"));
assert.equal(name, "centrifuge");
assert.ok(["5.6.0", "5.8.0"].includes(version), `Unexpected SDK version ${version}`);
const bundle = encoding === "protobuf" ? "centrifuge.protobuf.js" : "centrifuge.js";
require(path.join(sdk, "dist", bundle));

const encode = (value) => encoding === "protobuf" ? new TextEncoder().encode(value) : value;
const decode = (value) => encoding === "protobuf" ? new TextDecoder().decode(value) : value;

async function waitFor(values, count) {
    const deadline = performance.now() + 2000;
    while (values.length < count && performance.now() < deadline) {
        await sleep(5);
    }
    assert.equal(values.length, count, JSON.stringify(values));
}

async function main() {
    const client = new globalThis.Centrifuge(endpoint, { token, timeout: 2000 });
    const stream = client.newSubscription("cursors:room");
    const map = client.newMapSubscription("maps:room");
    const plain = client.newSubscription("plain");
    const streamValues = [];
    const mapValues = [];
    const plainValues = [];
    stream.on("publication", ({ data }) => streamValues.push(decode(data)));
    map.on("update", ({ key, data }) => mapValues.push([key, decode(data)]));
    plain.on("publication", ({ data }) => plainValues.push(decode(data)));

    // Control the advertised interval alone. Connection and command timers
    // stay on the real clock, and all publishes go through a mounted socket.
    const setTimeout = globalThis.setTimeout;
    const clearTimeout = globalThis.clearTimeout;
    const pending = new Map();
    globalThis.setTimeout = (callback, delay, ...args) => {
        if (delay !== 173) {
            return setTimeout(callback, delay, ...args);
        }
        const timer = Symbol();
        pending.set(timer, () => callback(...args));
        return timer;
    };
    globalThis.clearTimeout = (timer) => {
        if (typeof timer === "symbol") {
            pending.delete(timer);
        } else {
            clearTimeout(timer);
        }
    };
    const advance = (count) => {
        assert.equal(pending.size, count, "scheduled debounce timers");
        for (const [timer, callback] of [...pending]) {
            pending.delete(timer);
            callback();
        }
    };

    try {
        stream.subscribe();
        map.subscribe();
        plain.subscribe();
        client.connect();
        await Promise.all([stream.ready(), map.ready(), plain.ready()]);

        await stream.publish(encode("first"));
        await stream.publish(encode("replaced"));
        await stream.publish(encode("latest"));
        await client.publish(stream.channel, encode("direct"));
        await waitFor(streamValues, 2);
        assert.deepEqual(streamValues, ["first", "direct"]);
        advance(1);
        await waitFor(streamValues, 3);
        assert.deepEqual(streamValues, ["first", "direct", "latest"]);

        await stream.publish(encode("cancelled-on-unsubscribe"));
        stream.unsubscribe();
        assert.equal(pending.size, 0);
        stream.subscribe();
        await stream.ready();
        await stream.publish(encode("resubscribed"));
        await waitFor(streamValues, 4);
        assert.deepEqual(streamValues, ["first", "direct", "latest", "resubscribed"]);
        advance(1);

        await map.publish("a", encode("first"));
        await map.publish("a", encode("replaced"));
        await map.publish("a", encode("latest"));
        await map.publish("b", encode("independent"));
        await waitFor(mapValues, 2);
        assert.deepEqual(mapValues, [["a", "first"], ["b", "independent"]]);
        advance(2);
        await waitFor(mapValues, 3);
        assert.deepEqual(mapValues, [["a", "first"], ["b", "independent"], ["a", "latest"]]);
        await map.publish("a", encode("pending-at-disconnect"));

        await plain.publish(encode("first"));
        await plain.publish(encode("second"));
        await waitFor(plainValues, 2);
        assert.deepEqual(plainValues, ["first", "second"]);

        assert.equal(pending.size, 1, "map trailing publish is pending");
        client.disconnect();
        // v5.7.3 fixed pending debounce cleanup on disconnect.
        assert.equal(pending.size, version === "5.6.0" ? 1 : 0);
    } finally {
        client.disconnect();
        globalThis.setTimeout = setTimeout;
        globalThis.clearTimeout = clearTimeout;
    }
}

main().catch((err) => {
    console.error(err);
    process.exitCode = 1;
});
