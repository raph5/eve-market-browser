import { esiStore, type DayMetric } from "@app/esiStore.server";
import { json, type LoaderFunctionArgs } from "@remix-run/node";
import type { ClientLoaderFunctionArgs } from "@remix-run/react";

// Errors are returned as data, never thrown: a thrown error from a fetcher
// would bubble up to the history tab's ErrorBoundary with no way to retry.
export type DayMetricResult =
  | { ok: true, metrics: DayMetric[] }
  | { ok: false, error: string }

export async function loader({
  request,
}: LoaderFunctionArgs) {
  const url = new URL(request.url)
  const typeId = parseInt(url.searchParams.get("type") ?? "")
  const regionId = parseInt(url.searchParams.get("region") ?? "")
  if (!Number.isFinite(typeId) || !Number.isFinite(regionId)) {
    return json<DayMetricResult>({ ok: false, error: "Type or Region Not Found" }, { status: 404 })
  }

  try {
    const metrics = await esiStore.getDayMetic(typeId, regionId)
    return json<DayMetricResult>({ ok: true, metrics })
  } catch (error) {
    console.log(error);
    return json<DayMetricResult>({ ok: false, error: "Internal Server Error" }, { status: 500 })
  }
}

// Catches failures that never reach the loader (network error, proxy timeout).
export async function clientLoader({
  serverLoader,
}: ClientLoaderFunctionArgs): Promise<DayMetricResult> {
  try {
    return await serverLoader<typeof loader>()
  } catch (error) {
    console.error(error)
    return { ok: false, error: "Could not reach the server" }
  }
}
