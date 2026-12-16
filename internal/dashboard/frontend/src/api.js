import {useEffect, useState} from "react";

export function urlFor(path, collection, params = {}) {
  return `${path}?${new URLSearchParams({collection, ...params})}`;
}

export async function request(path, signal, options) {
  const response = await fetch(path, {signal, ...options});
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new Error(body?.error || `Request failed (${response.status}).`);
  }
  return response.json();
}

export function useResource(url, revision = 0) {
  const [result, setResult] = useState(null);

  useEffect(() => {
    if (!url) return;
    const controller = new AbortController();
    request(url, controller.signal).then(
      (data) => {
        if (!controller.signal.aborted) setResult({url, revision, data});
      },
      (error) => {
        if (!controller.signal.aborted) setResult({url, revision, error: error.message});
      },
    );
    return () => controller.abort();
  }, [url, revision]);

  if (result?.url === url && result.revision === revision) return result;
  // Keep the last values visible while refreshing the same resource.
  return {loading: Boolean(url), data: result?.url === url ? result.data : undefined};
}

export const formatCount = new Intl.NumberFormat().format;
export const formatScore = new Intl.NumberFormat(undefined, {maximumSignificantDigits: 5}).format;
