// Forwarding /api to the gateway keeps the browser on one origin, so the gateway needs no CORS.
const gateway = process.env.GATEWAY_URL || 'http://localhost:8080';

export default {
  async rewrites() {
    return [{ source: '/api/:path*', destination: `${gateway}/:path*` }];
  },
};
