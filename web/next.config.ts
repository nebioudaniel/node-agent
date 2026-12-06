import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  /* config options here */
  cacheComponents: true,
  partialPrefetching: true,
  // Emit .next/standalone so the Docker image can run `node server.js`
  // without node_modules or the Next CLI in the final stage.
  output: "standalone",
  turbopack: {
    rules: {
      "*.css": {
        loaders: ["@tailwindcss/turbopack"],
        as: "*.css",
      },
    },
  },
  async rewrites() {
    // Inside Docker the coordinator is a sibling service, not localhost.
    // The value is read when Next builds the route manifest, so the image is
    // built with the compose service name. Override it for other setups:
    //   COORDINATOR_URL=http://10.0.0.5:9090 npm run build
    const coordinatorURL = process.env.COORDINATOR_URL || "http://coordinator:9090";
    return [
      {
        source: "/api/:path*",
        destination: `${coordinatorURL}/:path*`,
      },
    ];
  },
};

export default nextConfig;
