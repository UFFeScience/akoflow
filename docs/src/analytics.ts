const measurementId = "G-TFFKLRXBNB";
const productionHosts = new Set(["akoflow.com", "www.akoflow.com"]);

type AnalyticsWindow = Window & {
  dataLayer?: IArguments[];
  gtag?: (...args: unknown[]) => void;
};

function initializeAnalytics() {
  if (!productionHosts.has(window.location.hostname)) return;
  const browser = window as AnalyticsWindow;
  if (browser.gtag) return browser.gtag;

  browser.dataLayer ??= [];
  browser.gtag = function () {
    browser.dataLayer?.push(arguments);
  };
  browser.gtag("js", new Date());
  browser.gtag("config", measurementId, {
    send_page_view: false,
    allow_google_signals: false,
  });

  const script = document.createElement("script");
  script.async = true;
  script.src = `https://www.googletagmanager.com/gtag/js?id=${measurementId}`;
  document.head.append(script);
  return browser.gtag;
}

if (
  typeof window !== "undefined" &&
  productionHosts.has(window.location.hostname)
) {
  document.addEventListener("click", (event) => {
    if (!(event.target instanceof Element)) return;
    const link = event.target.closest("a[href]");
    if (!(link instanceof HTMLAnchorElement)) return;
    const url = new URL(link.href);
    if (url.origin !== "https://github.com") return;

    const releasePath =
      /^\/UFFeScience\/(akoflow|akoflow-desktop)\/releases(?:\/latest|\/tag\/[^/]+)?\/?$/i;
    if (releasePath.test(url.pathname)) {
      initializeAnalytics()?.("event", "desktop_release_click");
      return;
    }

    const asset = url.pathname.match(
      /^\/UFFeScience\/(?:akoflow|akoflow-desktop)\/releases\/download\/(v?[\w.-]+)\/(Akoflow-Desktop-[\w.-]+-(mac|win|linux)-[\w.-]+\.(?:dmg|zip|exe|deb|AppImage))$/i,
    );
    if (!asset) return;

    const [, version, filename, assetPlatform] = asset;
    const platform = assetPlatform.toLowerCase();
    initializeAnalytics()?.("event", "desktop_download_click", {
      desktop_version: version,
      desktop_platform:
        platform === "mac" ? "macos" : platform === "win" ? "windows" : "linux",
      file_name: filename,
    });
  });
}

export function onRouteDidUpdate({
  location,
  previousLocation,
}: {
  location: { pathname: string };
  previousLocation?: { pathname: string } | null;
}) {
  if (location.pathname === previousLocation?.pathname) return;
  initializeAnalytics()?.("event", "page_view", {
    page_location: window.location.origin + location.pathname,
    page_title: document.title,
  });
}
