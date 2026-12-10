// One Git repository, two Vercel projects with independent build contracts.
// Origo API is marked at project level with ORIGO_DEPLOYMENT=1. The project
// ID is an additional safeguard if that env flag is unavailable during build.
const origo =
  process.env.ORIGO_DEPLOYMENT === '1' ||
  process.env.VERCEL_PROJECT_ID === 'prj_Jji2WKNFx1wpqCEKi35IMXVr7Wno';

export const config = origo
  ? {
      framework: null,
      // The Origo project previously inherited a root Bun install command.
      // It is Go-only and the monorepo intentionally has no root package.json.
      installCommand: '',
      functions: { 'api/*.go': { maxDuration: 300 } },
      rewrites: [
        { source: '/mcp', destination: '/api/mcp' },
        // keymaster protected resource metadata (RFC 9728), served by the same function.
        { source: '/.well-known/oauth-protected-resource', destination: '/api/mcp?keymaster=metadata' },
        { source: '/.well-known/oauth-protected-resource/mcp', destination: '/api/mcp?keymaster=metadata' }
      ],
      git: { deploymentEnabled: false }
    }
  : {
      installCommand: 'cd docs && bun install --frozen-lockfile --ignore-scripts',
      git: { deploymentEnabled: false }
    };
