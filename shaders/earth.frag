#version 460 core
// Earth mode globe (docs/M3.2.md R2): orthographic sphere lit by the real
// sun over NASA imagery — Blue Marble surface, Black Marble city lights —
// plus a cloud layer, ocean depth tint, sun glint and an atmosphere rim.

#include <flutter/runtime_effect.glsl>

uniform vec2 uCenter;
uniform float uRadius;
uniform vec2 uView;   // lon0, lat0 (radians): the point facing the viewer
uniform vec3 uSun;    // unit vector towards the sun, world space
uniform float uTime;
uniform vec2 uTexel;  // 1 / day texture size
uniform float uZoom;  // 0: the whole globe, 1: zoomed into a country
uniform float uSharp; // 1 when uDetail holds a picture
uniform vec4 uWindow; // where uDetail lies on the map: left, top, width, height
uniform sampler2D uDay;    // Blue Marble (flat navy ocean)
uniform sampler2D uNight;  // city lights, grey
uniform sampler2D uClouds; // cloud cover, grey
uniform sampler2D uDetail; // sharp Blue Marble of the zoomed country

out vec4 fragColor;

const float PI = 3.14159265;
const vec3 kOcean = vec3(0.043, 0.039, 0.196); // Blue Marble's ocean fill

float hash(vec3 p) {
  p = fract(p * 0.3183099 + 0.1);
  p *= 17.0;
  return fract(p.x * p.y * p.z * (p.x + p.y + p.z));
}

float noise(vec3 x) {
  vec3 i = floor(x);
  vec3 f = fract(x);
  f = f * f * (3.0 - 2.0 * f);
  return mix(mix(mix(hash(i + vec3(0, 0, 0)), hash(i + vec3(1, 0, 0)), f.x),
                 mix(hash(i + vec3(0, 1, 0)), hash(i + vec3(1, 1, 0)), f.x), f.y),
             mix(mix(hash(i + vec3(0, 0, 1)), hash(i + vec3(1, 0, 1)), f.x),
                 mix(hash(i + vec3(0, 1, 1)), hash(i + vec3(1, 1, 1)), f.x), f.y), f.z);
}

vec3 toWorld(vec3 v, float cl, float sl, float cp, float sp) {
  float y = v.y * cp + v.z * sp;
  float z1 = -v.y * sp + v.z * cp;
  return vec3(v.x * cl + z1 * sl, y, -v.x * sl + z1 * cl);
}

vec3 toView(vec3 w, float cl, float sl, float cp, float sp) {
  float x1 = w.x * cl - w.z * sl;
  float z1 = w.z * cl + w.x * sl;
  return vec3(x1, w.y * cp - z1 * sp, w.y * sp + z1 * cp);
}

float waterColor(vec3 c) {
  return 1.0 - smoothstep(0.03, 0.09, distance(c, kOcean));
}

// Fold horizontal UV around 0.5 so both texture coordinates stay C0-continuous
// across the 0/1 wrap seam. This eliminates 2x2 quad mipmap derivative spikes
// without needing textureGrad (unsupported in Flutter runtime effects).
float water(vec2 uv) {
  float u = fract(uv.x);
  float v = clamp(uv.y, 0.0, 1.0);
  float du = abs(u - 0.5);
  vec3 c = mix(
    texture(uDay, vec2(0.5 - du, v)).rgb,
    texture(uDay, vec2(0.5 + du, v)).rgb,
    step(0.5, u)
  );
  return waterColor(c);
}

void main() {
  vec2 frag = FlutterFragCoord().xy;
  vec2 p = (frag - uCenter) / uRadius;
  p.y = -p.y;
  float r = length(p);
  float cl = cos(uView.x), sl = sin(uView.x), cp = cos(uView.y), sp = sin(uView.y);
  vec3 sunV = toView(uSun, cl, sl, cp, sp);

  // One exit (Flutter issue #190809: early returns beside texture samples
  // can fail to compile on Windows).
  // ---- outside the disc: thin atmosphere halo, brighter towards the sun
  if (r > 1.0) {
    float h = 1.0 - smoothstep(1.0, 1.10, r);
    vec2 dir = p / r;
    float lit = clamp(dot(dir, sunV.xy) * 0.7 + 0.5, 0.12, 1.0);
    vec3 c = vec3(0.36, 0.62, 1.0) * lit;
    float a = h * h * h * 0.85 * lit;
    fragColor = vec4(c * a, a);
  } else {
    // ---- the disc
    vec3 nV = vec3(p, sqrt(max(0.0, 1.0 - r * r)));
    vec3 n = toWorld(nV, cl, sl, cp, sp);
    float lat = asin(clamp(n.y, -1.0, 1.0));
    float lon = (n.x == 0.0 && n.z == 0.0) ? 0.0 : atan(n.x, n.z);
    vec2 uv = vec2((lon + PI) / (2.0 * PI), (PI * 0.5 - lat) / PI);

    float du = abs(uv.x - 0.5);
    vec2 uvL = vec2(0.5 - du, uv.y);
    vec2 uvR = vec2(0.5 + du, uv.y);
    float side = step(0.5, uv.x);

    vec3 day = mix(texture(uDay, uvL).rgb, texture(uDay, uvR).rgb, side);
    // The sharp picture where there is one, its edges faded into the rest.
    vec2 q = vec2(fract(uv.x - uWindow.x), uv.y - uWindow.y) / uWindow.zw;
    vec2 rim = smoothstep(0.0, 0.04, q) * smoothstep(0.0, 0.04, 1.0 - q);
    day = mix(day, texture(uDetail, clamp(q, 0.0, 1.0)).rgb, uSharp * rim.x * rim.y);
    float w = waterColor(day);

    // ---- ocean: deep blue, lighter over the continental shelf near coasts
    float nearLand = 0.0;
    for (int i = 0; i < 8; i++) {
      float a = float(i) * PI * 0.25;
      vec2 d = vec2(cos(a), sin(a));
      nearLand += 1.0 - water(uv + d * uTexel * 6.0);
      nearLand += 1.0 - water(uv + d * uTexel * 16.0);
    }
    nearLand = clamp(nearLand / 16.0 * 2.2, 0.0, 1.0);
    float on = noise(n * 18.0) * 0.5 + noise(n * 45.0) * 0.5;
    vec3 deep = vec3(0.020, 0.090, 0.300);
    vec3 open = vec3(0.040, 0.200, 0.480);
    vec3 shelf = vec3(0.090, 0.430, 0.620);
    vec3 ocean = mix(deep, open, 0.55 + 0.25 * on);
    ocean = mix(ocean, shelf, nearLand);

    vec3 land = pow(day, vec3(0.92)) * 1.12;
    vec3 surface = mix(land, ocean, w);

    // ---- clouds drift eastward slowly
    float cu = fract(uv.x + uTime * 0.0006);
    float cdu = abs(cu - 0.5);
    float cL = texture(uClouds, vec2(0.5 - cdu, uv.y)).r;
    float cR = texture(uClouds, vec2(0.5 + cdu, uv.y)).r;
    float cWrap = smoothstep(0.498, 0.5, cdu);
    float cloud = mix(mix(cL, cR, step(0.5, cu)), 0.5 * (cL + cR), cWrap);
    // Zoomed in, the land is what matters: the clouds clear.
    cloud = smoothstep(0.12, 0.85, cloud) * (1.0 - 0.9 * uZoom);

    // ---- lighting
    float ndl = dot(n, uSun);
    float dayAmt = smoothstep(-0.08, 0.20, ndl);
    float diff = pow(clamp(ndl, 0.0, 1.0), 0.55) * 1.05 + 0.10;
    vec3 col = surface * diff * dayAmt * (1.0 - 0.28 * cloud);

    vec3 halfDir = sunV + vec3(0.0, 0.0, 1.0);
    vec3 hv = halfDir * inversesqrt(max(dot(halfDir, halfDir), 1e-8));
    float spec = pow(max(dot(nV, hv), 0.0), 120.0) * w * dayAmt * (1.0 - cloud);
    col += vec3(1.0, 0.94, 0.85) * spec * 0.6;

    col = mix(col, vec3(1.0) * (diff * dayAmt + 0.015), cloud * 0.92);

    // ---- night: Black Marble lights, faint moonlit continents
    float night = 1.0 - dayAmt;
    float lights = mix(texture(uNight, uvL).r, texture(uNight, uvR).r, side);
    lights = smoothstep(0.08, 0.9, lights);
    col += vec3(1.0, 0.72, 0.40) * lights * night * mix(1.25, 1.15, uZoom) * (1.0 - cloud * 0.75);
    // Zoomed in it stays night, with moonlight enough to make out the coasts.
    col += (surface * mix(0.07, 0.17, uZoom) + vec3(0.004, 0.008, 0.022)) * night;

    // ---- atmosphere rim
    float fres = pow(1.0 - nV.z, 2.8);
    col += vec3(0.32, 0.58, 1.0) * fres * (0.10 + 0.9 * smoothstep(-0.25, 0.6, ndl)) * 0.85;

    col = col / (1.0 + col * 0.15);

    // Blend the last pixels of the disc into the halo instead of into the
    // background, so no dark outline shows at the limb.
    float lit0 = clamp(dot(p / max(r, 1e-4), sunV.xy) * 0.7 + 0.5, 0.12, 1.0);
    vec3 halo = vec3(0.36, 0.62, 1.0) * lit0;
    float edge = smoothstep(0.985, 1.0, r);
    col = mix(col, halo, edge * 0.85);
    fragColor = vec4(col, 1.0);
  }
}
