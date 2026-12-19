/*
 * The production server code
 *
 * bundle.sh packs this file, the remix server build and all the dependencies in
 * a single index.js that sits next to the client directory
 */

import { fileURLToPath } from "node:url";
import { createRequestHandler } from "@remix-run/express";
import { installGlobals } from "@remix-run/node";
import compression from "compression";
import express from "express";
import morgan from "morgan";

installGlobals();

const remixHandler = createRequestHandler({
  build: await import("./build/server/index.js"),
  mode: "production",
});

const clientDir = fileURLToPath(new URL("./client", import.meta.url));

const app = express();
app.use(compression());
// http://expressjs.com/en/advanced/best-practice-security.html#at-a-minimum-disable-x-powered-by-header
app.disable("x-powered-by");
// everything else (like favicon.ico) is cached for an hour. You may want to be
// more aggressive with this caching.
app.use(express.static(clientDir, { maxAge: "1h" }));
app.use(morgan(":date[web] :method :url :status :response-time ms"));

// handle SSR requests
app.all("*", remixHandler);

const port = process.env.PORT || 3000;
app.listen(port, () =>
  console.log(`Express server listening at http://localhost:${port}`)
);
