// Custom Redocly CLI plugin enforcing HUGO OpenAPI contract rules
// (CON-OPENAPI-SYNC, docs/spec/AUTH-TENANCY.md, docs/spec/DOCS-IN-CODE.md).

const VALID_AUDIENCES = new Set(['external', 'internal']);
const VALID_STATUSES = new Set(['planned', 'implemented', 'deprecated']);

function decodePointerSegment(seg) {
  return seg.replace(/~1/g, '/').replace(/~0/g, '~');
}

function formatOperationLabel(op, ctx) {
  const opId =
    typeof op?.operationId === 'string' && op.operationId.trim() !== ''
      ? op.operationId.trim()
      : '<missing operationId>';

  const ptr = ctx?.location?.pointer || '';
  const parts = ptr.replace(/^#\//, '').split('/').filter(Boolean);
  if (parts.length >= 2) {
    const method = decodePointerSegment(parts[parts.length - 1]).toUpperCase();
    const path = decodePointerSegment(parts[parts.length - 2]);
    return `${method} ${path} (${opId})`;
  }
  return opId;
}

function isPlainObject(v) {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

function isNonEmptyString(v) {
  return typeof v === 'string' && v.trim().length > 0;
}

// Follows single or chained $ref links while preserving each target document's
// source URI (`from`) so local `#/...` references inside referenced files
// resolve against their own document rather than the originating path fragment.
export function resolveRef(node, ctx, initialFrom) {
  let cur = node;
  let currentFrom = initialFrom ?? ctx?.location?.source?.absoluteRef;
  const seen = new Set();

  while (
    cur &&
    typeof cur === 'object' &&
    typeof cur.$ref === 'string' &&
    typeof ctx?.resolve === 'function'
  ) {
    const refKey = `${currentFrom ?? ''}::${cur.$ref}`;
    if (seen.has(refKey)) {
      break;
    }
    seen.add(refKey);

    const resolved =
      currentFrom !== undefined ? ctx.resolve(cur, currentFrom) : ctx.resolve(cur);
    if (!resolved || resolved.node === undefined) {
      break;
    }
    cur = resolved.node;
    if (resolved.location?.source?.absoluteRef) {
      currentFrom = resolved.location.source.absoluteRef;
    }
  }

  return { node: cur, from: currentFrom };
}

function hasExamplesContainer(obj) {
  if (!isPlainObject(obj)) {
    return false;
  }
  if (obj.example !== undefined) {
    return true;
  }
  if (isPlainObject(obj.examples) && Object.keys(obj.examples).length > 0) {
    return true;
  }
  if (Array.isArray(obj.examples) && obj.examples.length > 0) {
    return true;
  }
  return false;
}

function mediaTypeHasExample(mediaObj, ctx, from) {
  const { node: resolved, from: mediaFrom } = resolveRef(mediaObj, ctx, from);
  if (!isPlainObject(resolved)) {
    return false;
  }
  if (hasExamplesContainer(resolved)) {
    return true;
  }
  if (resolved.schema) {
    const { node: schema } = resolveRef(resolved.schema, ctx, mediaFrom);
    if (hasExamplesContainer(schema)) {
      return true;
    }
  }
  return false;
}

export default function hugoOpenAPIPlugin() {
  return {
    id: 'hugo',
    rules: {
      oas3: {
        'require-operation-id': () => ({
          Operation(op, ctx) {
            if (!isNonEmptyString(op?.operationId)) {
              ctx.report({
                message: `Operation ${formatOperationLabel(op, ctx)} must declare a non-empty operationId.`,
              });
            }
          },
        }),

        'require-x-audience': () => ({
          Operation(op, ctx) {
            const audience = op?.['x-audience'];
            if (!isNonEmptyString(audience) || !VALID_AUDIENCES.has(audience.trim())) {
              ctx.report({
                message: `Operation ${formatOperationLabel(op, ctx)} must declare x-audience ("external" or "internal").`,
              });
            }
          },
        }),

        'require-security-and-authz': () => ({
          Operation(op, ctx) {
            const label = formatOperationLabel(op, ctx);
            const security = op?.security;

            if (!Array.isArray(security)) {
              ctx.report({
                message: `Operation ${label} must declare security (non-empty scheme with x-authz, or security: [] with x-public-reason).`,
              });
              return;
            }

            if (security.length === 0) {
              if (!isNonEmptyString(op?.['x-public-reason'])) {
                ctx.report({
                  message: `Public operation ${label} with security: [] must declare a non-empty x-public-reason.`,
                });
              }
              return;
            }

            const hasAnonymousEntry = security.some(
              (item) => !isPlainObject(item) || Object.keys(item).length === 0,
            );
            if (hasAnonymousEntry) {
              ctx.report({
                message: `Operation ${label} must not use empty security requirement {}; use security: [] with x-public-reason for public routes.`,
              });
            }

            const authz = op?.['x-authz'];
            if (
              !isPlainObject(authz) ||
              !isNonEmptyString(authz.obj) ||
              !isNonEmptyString(authz.act)
            ) {
              ctx.report({
                message: `Protected operation ${label} must declare x-authz with non-empty obj and act (or be public with security: [] and x-public-reason).`,
              });
            }
          },
        }),

        'require-error-responses': () => ({
          Operation(op, ctx) {
            const label = formatOperationLabel(op, ctx);
            const responses = op?.responses;
            if (!isPlainObject(responses)) {
              ctx.report({
                message: `Operation ${label} must declare error responses.`,
              });
              return;
            }

            const codes = Object.keys(responses);
            const has4xx = codes.some((c) => /^4[0-9xX]{2}$/.test(c));
            const has5xx = codes.some((c) => /^5[0-9xX]{2}$/.test(c));
            const hasDefault = codes.includes('default');

            if (op?.['x-audience'] === 'external') {
              if (!has4xx) {
                ctx.report({
                  message: `External operation ${label} must declare at least one 4xx error response.`,
                });
              }
              if (!has5xx && !hasDefault) {
                ctx.report({
                  message: `External operation ${label} must declare at least one 5xx (or default) error response.`,
                });
              }
              return;
            }

            if (!has4xx && !has5xx && !hasDefault) {
              ctx.report({
                message: `Operation ${label} must declare at least one error response (4xx, 5xx, or default).`,
              });
            }
          },
        }),

        'require-operation-example': () => ({
          Operation(op, ctx) {
            const label = formatOperationLabel(op, ctx);
            let opHasExample = false;

            if (op?.requestBody) {
              const { node: rb, from: rbFrom } = resolveRef(op.requestBody, ctx);
              if (isPlainObject(rb?.content)) {
                for (const [mediaType, mediaObj] of Object.entries(rb.content)) {
                  if (mediaTypeHasExample(mediaObj, ctx, rbFrom)) {
                    opHasExample = true;
                  } else {
                    ctx.report({
                      message: `Operation ${label} requestBody media type "${mediaType}" must define an example or examples.`,
                    });
                  }
                }
              }
            }

            if (isPlainObject(op?.responses)) {
              for (const [statusCode, rawResp] of Object.entries(op.responses)) {
                const isRef = isPlainObject(rawResp) && typeof rawResp.$ref === 'string';
                const { node: resp, from: respFrom } = resolveRef(rawResp, ctx);
                if (!isPlainObject(resp?.content)) {
                  continue;
                }
                for (const [mediaType, mediaObj] of Object.entries(resp.content)) {
                  if (mediaTypeHasExample(mediaObj, ctx, respFrom)) {
                    opHasExample = true;
                  } else if (!isRef && /^2[0-9xX]{2}$/.test(statusCode)) {
                    ctx.report({
                      message: `Operation ${label} response ${statusCode} media type "${mediaType}" must define an example or examples.`,
                    });
                  }
                }
              }
            }

            if (Array.isArray(op?.parameters)) {
              for (const rawParam of op.parameters) {
                const { node: param, from: paramFrom } = resolveRef(rawParam, ctx);
                if (hasExamplesContainer(param)) {
                  opHasExample = true;
                } else if (param?.schema) {
                  const { node: schema } = resolveRef(param.schema, ctx, paramFrom);
                  if (hasExamplesContainer(schema)) {
                    opHasExample = true;
                  }
                }
              }
            }

            if (!opHasExample) {
              ctx.report({
                message: `Operation ${label} must include at least one example (on requestBody, responses, or parameters).`,
              });
            }
          },
        }),

        'valid-x-status': () => ({
          Operation(op, ctx) {
            const label = formatOperationLabel(op, ctx);
            const status = op?.['x-status'];
            if (status !== undefined) {
              if (!isNonEmptyString(status) || !VALID_STATUSES.has(status.trim())) {
                ctx.report({
                  message: `Operation ${label} has invalid x-status "${String(status)}" (expected "planned", "implemented", or "deprecated").`,
                });
              }
            }
            if (op?.['x-ticket'] !== undefined && !isNonEmptyString(op?.['x-ticket'])) {
              ctx.report({
                message: `Operation ${label} declares x-ticket but its value is empty.`,
              });
            }
          },
        }),

        'require-planned-ticket': () => ({
          Operation(op, ctx) {
            const label = formatOperationLabel(op, ctx);
            const status = op?.['x-status'];
            if (!isNonEmptyString(status) || status.trim() !== 'planned') {
              return;
            }
            if (!isNonEmptyString(op?.['x-ticket'])) {
              ctx.report({
                message: `Planned operation ${label} with x-status: planned must declare a non-empty x-ticket.`,
              });
            }
          },
        }),
      },
    },
  };
}
