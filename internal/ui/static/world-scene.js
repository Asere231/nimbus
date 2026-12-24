// The 3D world, drawn by Three.js: land, sea, sky, light and everything that
// stands. What stands where is world-town.js; what a building looks like is
// world-models.js. It draws only when it is told to.
//
// Ten thousand buildings are drawn as copies of a few models: one call to the
// graphics card for each model, near or far. Which copies are in view, and
// which are near, is worked out here for every picture.

import { project, unproject } from "./map-geo.js";
import { lifeOf, shipAt, gullAt, personAt } from "./map-life.js";
import { buildTown } from "./world-town.js";
import { modelOf } from "./world-models.js";
import { linear, PAT, tone } from "./world-mesh.js";
import { hitBox, PLOT, SEA } from "./world-geo.js";
import { paintTheotokos, APSE } from "./world-icon.js";

const SUN = [-0.84, 0.25, 0.46], HAZE = 0xf0c48e, GOLD = 0xffc93c, PAPER = 0xfbf3dc, INK = 0x2a0b2e;
const NEAR = 260;                       // metres within which a building has its windows
const PROPS = { bollard: 300, stele: 700, stoa: 3000, stall: 520, crane: 1500, fountain: 1200, standard: 2600, standards: 1500, tree: 3000, olive: 2400, pine: 3400, plinth: 2600 };
const MASS = 900;                       // metres past which a plain house is two boxes
const PUFFS = 4, MOST_SMOKES = 60;

// Said twice, once for each step of the shader.
const NOISE = `
float hash21(vec2 p) { p = fract(p * vec2(123.34, 456.21)); p += dot(p, p + 45.32); return fract(p.x * p.y); }
float soft(vec2 p) { vec2 i = floor(p), f = fract(p); f = f * f * (3. - 2. * f); return mix(mix(hash21(i), hash21(i + vec2(1, 0)), f.x), mix(hash21(i + vec2(0, 1)), hash21(i + vec2(1, 1)), f.x), f.y); }
`;

export async function createWorldScene(host) {
  // Imported here rather than at the top: no other view needs it.
  const T = await import("./vendor/three.min.js");
  const small = window.innerWidth < 900;
  const canvas = document.createElement("canvas");
  canvas.setAttribute("aria-hidden", "true");
  const renderer = new T.WebGLRenderer({ canvas, antialias: true, powerPreference: "high-performance" });
  renderer.toneMapping = T.ACESFilmicToneMapping; renderer.toneMappingExposure = 1.06;
  renderer.shadowMap.enabled = true;
  renderer.info.autoReset = false;
  host.prepend(canvas);
  let lost = false;
  canvas.addEventListener("webglcontextlost", (ev) => { ev.preventDefault(); lost = true; });
  canvas.addEventListener("webglcontextrestored", () => { lost = false; if (api.onRestored) api.onRestored(); });

  const scene = new T.Scene(), camera = new T.PerspectiveCamera(50, 1, 1, 30000);
  scene.fog = new T.Fog(HAZE, 500, 9000);
  scene.add(new T.HemisphereLight(0xb9c6ee, 0xb98350, 1.5));
  const sun = new T.SunLight(0xffc27c, 4.7);
  sun.position.set(...SUN).multiplyScalar(1000);
  sun.castShadow = true; sun.shadow.mapSize.set(small ? 1024 : 2048, small ? 1024 : 2048);
  scene.add(sun);
  const clock = { value: 0 }, sunAt = { value: new T.Vector3(...SUN).normalize() };

  // ---- materials ----
  // One material for all that is built. `look` belongs to each copy: how far
  // it is faded, how lit its windows are, how solid it is and how sooty.
  const stone = new T.MeshLambertMaterial({ vertexColors: true });
  stone.onBeforeCompile = (s) => {
    s.uniforms.uSun = sunAt; s.uniforms.uTime = clock;
    s.vertexShader = s.vertexShader.replace("#include <common>", `#include <common>
attribute float pat; attribute vec4 look; varying float vPat; varying vec4 vLook; varying vec3 vP; varying vec3 vQ; varying vec3 vN; varying vec3 vW;`)
      .replace("#include <begin_vertex>", `#include <begin_vertex>
vPat = pat; vLook = look; vP = vQ = position; vN = normal; vec4 wp = vec4(position, 1.);
#ifdef USE_INSTANCING
wp = instanceMatrix * wp;
// A brick is as large as a brick, however large the building is made.
vP *= vec3(length(instanceMatrix[0].xyz), length(instanceMatrix[1].xyz), length(instanceMatrix[2].xyz));
#endif
vW = wp.xyz;`);
    s.fragmentShader = s.fragmentShader.replace("#include <common>", `#include <common>
uniform vec3 uSun; uniform float uTime; varying float vPat; varying vec4 vLook; varying vec3 vP; varying vec3 vQ; varying vec3 vN; varying vec3 vW;${NOISE}`)
      .replace("#include <color_fragment>", `#include <color_fragment>
{
  // A pale thing lets some of what is behind it through, as a fine sieve.
  // Plain houses are only washed out: through a sieve they would be a fog.
  float solid = vLook.z * (1. - .5 * step(.9, vLook.x));
  if (solid < .99 && fract(52.9829189 * fract(dot(floor(gl_FragCoord.xy), vec2(.06711056, .00583715)))) > solid) discard;
  float px = length(fwidth(vP)), fine = 1. - smoothstep(.12, .7, px), rough = 1. - smoothstep(.5, 2.4, px);
  float along = abs(vN.x) > abs(vN.z) ? vP.z : vP.x;
  vec3 c = diffuseColor.rgb;
  if (vPat > .5 && vPat < 1.5) {
    // Four courses of brick, then two of white stone.
    float y = fract(vP.y / 1.7), band = smoothstep(.66, .69, y) - smoothstep(.97, 1., y);
    c = mix(c, vec3(.80, .70, .52), band * .75 * rough);
    float row = floor(vP.y / .212), j = min(abs(fract(vP.y / .212) - .5), 1.) ;
    c *= 1. - fine * (smoothstep(.36, .5, j) * .32 + (step(.93, fract(along / .62 + .5 * mod(row, 2.))) * .22)) * (1. - band);
    c *= .93 + .14 * soft(vec2(along, vP.y) * .5);
  } else if (vPat > 1.5 && vPat < 2.5) {
    float a = abs(vN.x) > abs(vN.z) ? vP.z : vP.x;
    c *= 1. - rough * .30 * smoothstep(.2, .5, abs(fract(a / .8) - .5)) - fine * .16 * step(.82, fract(vP.y / .42));
  } else if (vPat > 2.5 && vPat < 3.5) {
    vec2 q = abs(vN.y) > .5 ? vP.xz / vec2(1.9, 1.2) : vec2(along / 1.6, vP.y / .8);
    q.x += .5 * mod(floor(q.y), 2.);
    vec2 e = abs(fract(q) - .5);
    c *= 1. - rough * .26 * max(smoothstep(.44, .49, e.x), smoothstep(.41, .48, e.y));
    c *= .9 + .2 * mix(.5, hash21(floor(q)), rough);
  } else if (vPat > 7.5 && abs(vN.y) < .5) {
    // The front of a plain house: shops below, arched windows above. They
    // are painted here, so a whole city of them is a few boxes.
    float a = abs(vN.x) > abs(vN.z) ? vQ.z : vQ.x, shop = 1. - step(4.2, vQ.y);
    vec2 size = mix(vec2(3., 3.3), vec2(4., 4.2), shop), q = vec2(a, vQ.y - 4.2 * (1. - shop)) / size, id = floor(q);
    vec2 m = (fract(q) - vec2(.5, 0.)) * size; float R = mix(.52, 1.15, shop), foot = mix(.85, -1., shop), top = mix(1.95, 2.35, shop), h = hash21(id + floor(vW.xz / 40.) * 3.1);
    float s = m.y > top ? length(vec2(m.x, m.y - top)) - R : max(abs(m.x) - R, foot - m.y), e = max(px, .02);
    c *= .90 + .18 * soft(vec2(a, vP.y) * .45); c *= 1. - .12 * soft(vec2(a * 2.2, vP.y * .18));
    c = mix(c, c * 1.16, (1. - smoothstep(.16, .16 + e, s)) * rough * .8);
    vec3 hole = h < .62 ? vec3(.030, .020, .018) + .02 * h : h < .8 ? vec3(.10, .055, .03) : vec3(.05, .075, .055);
    c = mix(mix(c, hole, .30), mix(c, hole, 1. - smoothstep(-e, e, s)), 1. - smoothstep(.35, 1.6, px));
    // Little light comes down into a street.
    c *= .62 + .38 * smoothstep(-2., 15., vQ.y);
  } else if (vPat > 6.5) c *= .92 + .16 * soft(vec2(along, vP.y) * .8);
  else if (vPat < .5 && abs(vN.y) > .9) c *= .92 + .16 * soft(vW.xz * .35);
  c = mix(c, vec3(.055, .045, .05), vLook.w);
  c = mix(c, vec3(.60, .45, .26), vLook.x * .72);
  diffuseColor.rgb = c;
}`)
      .replace("#include <emissivemap_fragment>", `#include <emissivemap_fragment>
{
  vec3 V = normalize(cameraPosition - vW), Nw = normalize(cross(dFdx(vW), dFdy(vW)));
  float keep = (1. - vLook.x) * (1. - vLook.w);
  if (vPat > 3.5 && vPat < 4.5) {
    // Lamplight behind panes of alabaster.
    vec2 g = abs(fract(vec2(abs(vN.x) > abs(vN.z) ? vP.z : vP.x, vP.y) / .45) - .5);
    float bars = 1. - .4 * (1. - smoothstep(.12, .6, length(fwidth(vP)))) * step(.42, max(g.x, g.y));
    totalEmissiveRadiance += vec3(.92, .40, .09) * vLook.y * keep * bars;
    diffuseColor.rgb = mix(vec3(.035, .03, .05), diffuseColor.rgb * .55, vLook.y);
  } else if (vPat > 5.5 && vPat < 6.5) {
    float s = pow(max(dot(normalize(uSun + V), Nw), 0.), 24.);
    totalEmissiveRadiance += (diffuseColor.rgb * .28 + vec3(1.3, .85, .3) * s) * keep;
  } else if (vPat > 4.5 && vPat < 5.5) {
    float w = soft(vW.xz * .35 + uTime * .25) + soft(vW.zx * .6 - uTime * .2);
    totalEmissiveRadiance += mix(vec3(.015, .06, .07), vec3(.42, .36, .26), smoothstep(1.25, 1.75, w) * (1. - smoothstep(.3, 2.5, length(fwidth(vW.xz))))) * keep;
  }
}`)
      .replace("#include <fog_fragment>", HAZY);
  };

  // The haze is golden towards the sun and cool away from it.
  const HAZY = `#ifdef USE_FOG
  float hazy = smoothstep(fogNear, fogFar, vFogDepth), sunny = max(dot(normalize(vW - cameraPosition), uSun), 0.);
  gl_FragColor.rgb = mix(gl_FragColor.rgb, fogColor * mix(vec3(.93, .97, 1.06), vec3(1.16, 1.02, .80), pow(sunny, 3.)), hazy);
#endif`;
  // Smoke is thin at its edges.
  const mist = new T.MeshLambertMaterial({ transparent: true, depthWrite: false });
  mist.onBeforeCompile = (s) => {
    s.vertexShader = s.vertexShader.replace("#include <common>", "#include <common>\nattribute vec4 look; varying vec4 vLook; varying float vEdge;")
      .replace("#include <begin_vertex>", "#include <begin_vertex>\nvLook = look; vEdge = abs(dot(normalize((modelViewMatrix * instanceMatrix * vec4(position, 1.)).xyz), normalize(mat3(modelViewMatrix) * mat3(instanceMatrix) * normal)));");
    s.fragmentShader = s.fragmentShader.replace("#include <common>", "#include <common>\nvarying vec4 vLook; varying float vEdge;")
      .replace("#include <color_fragment>", "diffuseColor = vec4(mix(vec3(.78, .74, .70), vec3(.05, .045, .05), vLook.w), vLook.z * smoothstep(.05, .85, vEdge));");
  };

  const land = new T.MeshLambertMaterial({ color: 0xffffff });
  land.onBeforeCompile = (s) => {
    s.uniforms.uSun = sunAt;
    s.vertexShader = s.vertexShader.replace("#include <common>", "#include <common>\nattribute float wild; varying float vWild; varying vec3 vW; varying vec3 vN;")
      .replace("#include <begin_vertex>", "#include <begin_vertex>\nvWild = wild; vW = position; vN = normal;");
    s.fragmentShader = s.fragmentShader.replace("#include <common>", `#include <common>\nuniform vec3 uSun; varying float vWild; varying vec3 vW; varying vec3 vN;${NOISE}`)
      .replace("#include <color_fragment>", `#include <color_fragment>
{
  vec2 p = vW.xz / ${PLOT}.;
  float px = length(fwidth(vW.xz)), near = 1. - smoothstep(1., 6., px);
  float n = soft(p * .9) * .6 + soft(p * 3.1) * .4;
  vec3 c = mix(vec3(.46, .36, .15), vec3(.30, .29, .11), n);
  // Farms: strips of corn, stubble and green, in the low country.
  vec2 q = p + vec2(soft(p * .13), soft(p.yx * .13)) * 3.;
  vec2 farm = floor(q / 7.), in7 = q - farm * 7.;
  float across = step(.5, hash21(farm)), a = mix(in7.x, in7.y, across), b = mix(in7.y, in7.x, across);
  vec2 strip = vec2(floor(a / 1.15), floor(b / 3.4)) + farm * 9.;
  float h = hash21(strip + 3.7);
  vec3 crop = h < .3 ? vec3(.64, .44, .13) : h < .5 ? vec3(.55, .42, .19) : h < .72 ? vec3(.33, .37, .12) : h < .88 ? vec3(.44, .29, .14) : vec3(.70, .53, .22);
  float row = abs(fract(a * 9.) - .5);
  crop *= 1. - near * .28 * smoothstep(.25, .5, row);
  float edge = min(min(fract(a / 1.15), 1. - fract(a / 1.15)) * 1.15, min(fract(b / 3.4), 1. - fract(b / 3.4)) * 3.4);
  crop = mix(vec3(.23, .27, .10), crop, smoothstep(.03, .07 + px * .02, edge));
  float field = smoothstep(.34, .4, hash21(farm + 11.)) * smoothstep(.5, .95, vWild) * (1. - smoothstep(9., 22., vW.y)) * smoothstep(-.2, .5, vW.y) * smoothstep(.93, .98, vN.y);
  c = mix(c, crop, field);
  // Scrub on the hills, bare rock where it is steep, sand by the water.
  float up = smoothstep(14., 60., vW.y);
  c = mix(c, mix(vec3(.22, .25, .10), vec3(.42, .34, .20), soft(p * .55)), up * .85);
  c = mix(c, vec3(.46, .38, .29), smoothstep(.1, .34, 1. - vN.y) * smoothstep(4., 30., vW.y));
  c = mix(vec3(.72, .56, .33), c, smoothstep(-.5, .25, vW.y));
  diffuseColor.rgb = c;
}`)
      .replace("#include <fog_fragment>", HAZY);
  };

  const sky = new T.Mesh(new T.SphereGeometry(1, 32, 20), new T.ShaderMaterial({
    side: T.BackSide, depthWrite: false, depthTest: false, fog: false, uniforms: { uSun: sunAt, uTime: clock },
    vertexShader: "varying vec3 d; void main() { d = position; vec4 p = projectionMatrix * mat4(mat3(viewMatrix)) * vec4(position, 1.); gl_Position = vec4(p.xy, p.w * .99999, p.w); }",
    fragmentShader: `varying vec3 d; uniform vec3 uSun; uniform float uTime;${NOISE}
void main() {
  vec3 v = normalize(d); float h = max(v.y, 0.), s = max(dot(v, uSun), 0.);
  vec3 c = mix(vec3(.90, .61, .31), vec3(.79, .60, .47), smoothstep(0., .14, h));
  c = mix(c, vec3(.27, .40, .62), smoothstep(.08, .62, h));
  c += vec3(1., .55, .18) * (pow(s, 6.) * .28 + pow(s, 60.) * .5) + vec3(3., 2.2, 1.1) * smoothstep(.9994, .9997, s);
  // Long low clouds, lit from below.
  vec2 q = v.xz / (h + .16);
  float k = soft(q * vec2(1.1, 2.6) + uTime * .004) * .6 + soft(q * vec2(3., 7.) + uTime * .006) * .4;
  c = mix(c, mix(vec3(1.05, .74, .48), vec3(.62, .47, .50), smoothstep(.0, .5, h)), smoothstep(.47, .80, k) * smoothstep(.015, .10, h) * .72);
  gl_FragColor = vec4(c, 1.);
  #include <tonemapping_fragment>
  #include <colorspace_fragment>
}` }));
  sky.frustumCulled = false; sky.renderOrder = -10;
  scene.add(sky);

  const sea = new T.ShaderMaterial({
    transparent: true, uniforms: { uSun: sunAt, uTime: clock, uHaze: { value: new T.Color(HAZE) }, uFog: { value: new T.Vector3(500, 9000, 0) } },
    vertexShader: "attribute float off; varying float vOff; varying vec3 vW; void main() { vOff = off; vW = position; gl_Position = projectionMatrix * viewMatrix * vec4(position, 1.); }",
    fragmentShader: `uniform vec3 uSun; uniform vec3 uHaze; uniform vec3 uFog; uniform float uTime; varying float vOff; varying vec3 vW;${NOISE}
vec2 swell(vec2 p, float t) { vec2 g = vec2(0.); float a = 1.; mat2 m = mat2(.8, .6, -.6, .8); for (int i = 0; i < 4; i++) { float f = dot(p, vec2(.78, .62)) + t * (1. + .3 * float(i)) + 1.7 * soft(p * .35 + float(i) * 7.); g += a * cos(f) * vec2(.78, .62); p = m * p * 1.93; a *= .62; } return g; }
void main() {
  vec3 V = cameraPosition - vW; float far = length(V); V /= far;
  float px = length(fwidth(vW.xz)), calm = 1. - smoothstep(.8, 9., px);
  vec2 g = swell(vW.xz * .16, uTime * .9) * .075 * calm + (vec2(soft(vW.xz * .035 + uTime * .04), soft(vW.zx * .03 - uTime * .03)) - .5) * .10;
  vec3 N = normalize(vec3(-g.x, 1., -g.y));
  float f = .03 + .97 * pow(1. - max(dot(N, V), 0.), 5.);
  vec3 r = reflect(-V, N); r.y = abs(r.y);
  vec3 up = mix(vec3(.86, .62, .38), vec3(.30, .44, .62), smoothstep(.02, .55, r.y));
  float patch_ = soft(vW.xz * .012 + 3.) * .5 + soft(vW.xz * .045) * .5;
  vec3 deep = mix(vec3(.012, .085, .135), vec3(.02, .15, .19), patch_);
  vec3 body = mix(vec3(.13, .42, .40), deep, smoothstep(.15, 3.2, vOff + (patch_ - .5)));
  vec3 c = mix(body, up, min(f, .82));
  float glint = max(dot(r, uSun), 0.);
  c += vec3(2.8, 1.65, .65) * pow(glint, 160.) * (.4 + calm) + vec3(1.1, .56, .18) * pow(glint, 14.) * (.18 + .25 * calm);
  // Foam runs up the shore and back.
  float wash = vOff * 24. - 1.5 - 2. * sin(uTime * .6 + soft(vW.xz * .05) * 9.), lace = soft(vW.xz * .5 + uTime * .1);
  float foam = (1. - smoothstep(0., 4.5, abs(wash - 3.))) * smoothstep(.35, .7, lace) + (1. - smoothstep(.0, 2., wash)) * .75;
  foam += smoothstep(.80, .86, soft(vW.xz * vec2(.05, .11) + vec2(uTime * .05, 0.))) * smoothstep(.62, .8, lace) * calm * .4 * (1. - smoothstep(.6, 3., px));
  c = mix(c, vec3(.92, .86, .74), clamp(foam, 0., 1.) * (1. - smoothstep(3., 14., px)));
  c = mix(c, uHaze, smoothstep(uFog.x, uFog.y, far));
  gl_FragColor = vec4(c, smoothstep(-.12, .22, vOff) * mix(.72, 1., smoothstep(.1, 1.6, vOff)));
  #include <tonemapping_fragment>
  #include <colorspace_fragment>
}` });

  // ---- shapes, made once ----
  const shapes = new Map();
  function shape(kind, roof, v, fine) {
    const id = [kind, roof, v, fine].join("|");
    if (!shapes.has(id)) {
      const g = modelOf(kind, roof, v, fine), b = new T.BufferGeometry();
      for (const [name, size] of [["position", 3], ["normal", 3], ["color", 3], ["pat", 1]]) b.setAttribute(name, new T.BufferAttribute(g[name], size));
      shapes.set(id, { geometry: b, reach: Math.hypot(g.reach, g.top), wide: g.reach, top: g.top });
    }
    return shapes.get(id);
  }
  // A copy of a shape many times over. The look of each copy goes with it, so
  // every group has its own geometry that shares the shape's numbers.
  function many(s, n) {
    const g = new T.BufferGeometry();
    for (const [k, a] of Object.entries(s.geometry.attributes)) g.setAttribute(k, a);
    const look = new T.InstancedBufferAttribute(new Float32Array(Math.max(1, n) * 4), 4); look.setUsage(T.DynamicDrawUsage);
    g.setAttribute("look", look);
    const m = new T.InstancedMesh(g, stone, Math.max(1, n));
    m.instanceMatrix.setUsage(T.DynamicDrawUsage);
    m.count = 0; m.frustumCulled = false; m.castShadow = m.receiveShadow = true; m.look = look; m.matrixAutoUpdate = false;
    return m;
  }
  // forget frees what is a copy's own. The numbers of its shape are used by
  // others, and are kept on the graphics card.
  function forget(o) {
    if (o.look) for (const k of ["position", "normal", "color", "pat"]) o.geometry.deleteAttribute(k);
    o.geometry.dispose();
    if (o.isInstancedMesh) o.dispose();
  }
  const TURNS = [[1, 0], [0, 1], [-1, 0], [0, -1]];
  function place(m, i, x, y, z, c, s, k, look, tall = 1) {
    const a = m.instanceMatrix.array, o = i * 16;
    a[o] = c * k; a[o + 1] = 0; a[o + 2] = -s * k; a[o + 3] = 0; a[o + 4] = 0; a[o + 5] = k * tall; a[o + 6] = 0; a[o + 7] = 0;
    a[o + 8] = s * k; a[o + 9] = 0; a[o + 10] = c * k; a[o + 11] = 0; a[o + 12] = x; a[o + 13] = y; a[o + 14] = z; a[o + 15] = 1;
    m.look.array.set(look, i * 4);
  }
  const push = (m) => { m.instanceMatrix.needsUpdate = true; m.look.needsUpdate = true; };

  // ---- the mosaic of the apse ----
  let icon = null;
  function mosaic(it) {
    if (!icon) {
      const paint = new T.CanvasTexture(paintTheotokos((w, h) => Object.assign(document.createElement("canvas"), { width: w, height: h })));
      paint.colorSpace = T.SRGBColorSpace; paint.anisotropy = 8;
      // It glows a little of itself, as gold ground does in a dark church.
      icon = new T.MeshLambertMaterial({ map: paint, emissive: 0xffffff, emissiveMap: paint, emissiveIntensity: 0.34 });
    }
    const k = it.scale, x = it.x * PLOT + APSE.x * k, z = it.y * PLOT, w = (APSE.w * k) / 2, y0 = APSE.y * k, y1 = y0 + APSE.h * k;
    const g = flat([["position", 3, [x, y0, z + w, x, y0, z - w, x, y1, z - w, x, y0, z + w, x, y1, z - w, x, y1, z + w]], ["normal", 3, Array(6).fill([1, 0, 0]).flat()], ["uv", 2, [0, 0, 1, 0, 1, 1, 0, 0, 1, 1, 0, 1]]]);
    const m = new T.Mesh(g, icon); m.receiveShadow = true;
    return m;
  }

  // ---- the lighthouse's beam ----
  const glow = new T.MeshBasicMaterial({ vertexColors: true, side: T.DoubleSide, transparent: true, blending: T.AdditiveBlending, depthWrite: false, fog: false });
  function beamMesh(it) {
    const p = [], c = [], near = [0.032, 0.022, 0.009], L = 1000;
    for (const way of [1, -1]) for (const [a, b] of [[1, 0], [0, 1]]) for (const s of [1, -1]) {
      p.push(way * 3, 0, 0, way * L, a * s * 26, b * s * 46, way * L, 0, 0); c.push(...near, 0, 0, 0, 0.002, 0.001, 0);
    }
    const m = new T.Mesh(flat([["position", 3, p], ["color", 3, c]]), glow);
    m.position.set(it.x * PLOT, 52, it.y * PLOT); m.frustumCulled = false; m.renderOrder = 6;
    return m;
  }

  // ---- the world ----
  const fixed = [];                      // what a new model replaces
  let town = null, groups = [], life = null, moving = null, smokes = [], stale = true, dim = null, beam = null;
  const keepFixed = (o) => { fixed.push(o); scene.add(o); return o; };
  const drop = (o) => { scene.remove(o); forget(o); };

  function flat(arrays) {
    const g = new T.BufferGeometry();
    for (const [name, size, data] of arrays) g.setAttribute(name, new T.BufferAttribute(data instanceof Float32Array ? data : new Float32Array(data), size));
    return g;
  }

  function terrainMesh({ xs, ys, z, away }) {
    const W = xs.length, H = ys.length, n = (W - 1) * (H - 1) * 6, pos = new Float32Array(n * 3), nor = new Float32Array(n * 3), wild = new Float32Array(n);
    const up = new Float32Array(W * H * 3), far = new Float32Array(W * H);
    for (let j = 0; j < H; j++) for (let i = 0; i < W; i++) {
      const l = Math.max(0, i - 1), r = Math.min(W - 1, i + 1), t = Math.max(0, j - 1), b = Math.min(H - 1, j + 1);
      const dx = -(z[j * W + r] - z[j * W + l]) / ((xs[r] - xs[l]) * PLOT), dz = -(z[b * W + i] - z[t * W + i]) / ((ys[b] - ys[t]) * PLOT), k = Math.hypot(dx, 1, dz);
      up.set([dx / k, 1 / k, dz / k], (j * W + i) * 3); far[j * W + i] = Math.min(1, away(xs[i], ys[j]) / 1.4);
    }
    let o = 0;
    const put = (i, j) => { const k = j * W + i; pos.set([xs[i] * PLOT, z[k], ys[j] * PLOT], o * 3); nor.set(up.subarray(k * 3, k * 3 + 3), o * 3); wild[o++] = far[k]; };
    for (let j = 0; j < H - 1; j++) for (let i = 0; i < W - 1; i++) { put(i, j); put(i, j + 1); put(i + 1, j); put(i + 1, j); put(i, j + 1); put(i + 1, j + 1); }
    const m = new T.Mesh(flat([["position", 3, pos], ["normal", 3, nor], ["wild", 1, wild]]), land);
    m.receiveShadow = true;
    return m;
  }

  function seaMesh({ xs, ys, shore }) {
    const out = (l) => { const r = Array.from(l); for (let v = r[r.length - 1], s = 1.4; v < 420; s *= 1.22) { v += s; r.push(v); } return r; };
    const X = out(xs), Y = out(ys), pos = [], off = [];
    const D = Y.map((y) => X.map((x) => shore(x, y)));
    const put = (i, j) => { pos.push(X[i] * PLOT, SEA, Y[j] * PLOT); off.push(D[j][i]); };
    for (let j = 0; j < Y.length - 1; j++) for (let i = 0; i < X.length - 1; i++) {
      if (Math.max(D[j][i], D[j + 1][i], D[j][i + 1], D[j + 1][i + 1]) < -0.3) continue;
      put(i, j); put(i, j + 1); put(i + 1, j); put(i + 1, j); put(i, j + 1); put(i + 1, j + 1);
    }
    const m = new T.Mesh(flat([["position", 3, pos], ["off", 1, off]]), sea);
    m.frustumCulled = false; m.renderOrder = 1;
    return m;
  }

  function pavingMesh(list) {
    const pos = [], nor = [], col = [], pat = [];
    const quad = (a, b, c, d, n, hex, k) => { const l = linear(hex); for (const p of [a, b, c, a, c, d]) { pos.push(...p); nor.push(...n); col.push(...l); pat.push(k); } };
    for (const g of list) {
      const x0 = g.x * PLOT, x1 = (g.x + g.w) * PLOT, z0 = g.y * PLOT, z1 = (g.y + g.h) * PLOT, y = g.up;
      quad([x0, y, z0], [x0, y, z1], [x1, y, z1], [x1, y, z0], [0, 1, 0], g.color, g.pat);
      if (!g.skirt) continue;
      const b = y - g.skirt, c = tone(g.color, -0.15);
      quad([x0, b, z1], [x1, b, z1], [x1, y, z1], [x0, y, z1], [0, 0, 1], c, PAT.ashlar); quad([x1, b, z1], [x1, b, z0], [x1, y, z0], [x1, y, z1], [1, 0, 0], c, PAT.ashlar);
      quad([x1, b, z0], [x0, b, z0], [x0, y, z0], [x1, y, z0], [0, 0, -1], c, PAT.ashlar); quad([x0, b, z0], [x0, b, z1], [x0, y, z1], [x0, y, z0], [-1, 0, 0], c, PAT.ashlar);
    }
    const g = flat([["position", 3, pos], ["normal", 3, nor], ["color", 3, col], ["pat", 1, pat]]);
    g.setAttribute("look", new T.InstancedBufferAttribute(new Float32Array([0, 1, 1, 0]), 4));
    const m = new T.InstancedMesh(g, stone, 1);
    m.setMatrixAt(0, new T.Matrix4()); m.frustumCulled = false; m.receiveShadow = true;
    return m;
  }

  function setModel(model, ruins = []) {
    while (fixed.length) drop(fixed.pop());
    town = buildTown(model, ruins);
    keepFixed(terrainMesh(town.terrain)); keepFixed(seaMesh(town.terrain)); if (town.ground.length) keepFixed(pavingMesh(town.ground));
    for (const it of town.items) if (it.kind === "sophia") keepFixed(mosaic(it));
    const byShape = new Map();
    for (const it of town.items) {
      const id = [it.kind, it.roof, it.v].join("|");
      if (!byShape.has(id)) byShape.set(id, []);
      byShape.get(id).push(it);
    }
    groups = [...byShape.values()].map((list) => {
      const { kind, roof, v } = list[0], far = shape(kind, roof, v, false), near = shape(kind, roof, v, true), same = near.geometry.attributes.position.count - far.geometry.attributes.position.count < 60;
      const g = { kind, list, reach: near.reach, near: same ? null : keepFixed(many(near, Math.min(list.length, 700))), far: keepFixed(many(same ? near : far, list.length)), within: list[0].great ? 2600 : list[0].monument ? 750 : /^(tower|bastion|gate)$/.test(kind) ? 420 : NEAR, mass: kind === "tenement" ? keepFixed(many(shape("mass", 0, v, false), list.length)) : null, until: PROPS[kind] || Infinity };
      for (const it of list) { [it.c, it.s] = TURNS[it.turn]; it.X = it.x * PLOT; it.Z = it.y * PLOT; it.look = [0, it.lit, it.alpha, it.grime]; }
      return g;
    });
    for (const g of groups) if (g.mass) g.mass.castShadow = false;
    life = lifeOf(model);
    const mk = (kind, n) => keepFixed(many(shape(kind, 0, 0, true), n));
    beam = null; for (const it of town.items) if (it.beam) beam = keepFixed(beamMesh(it));
    moving = { ship: mk("ship", 24), dromon: mk("dromon", 16), gull: mk("gull", 5 * life.gulls.length), citizens: [0, 1, 2, 3, 4].map((i) => mk("citizen" + i, life.people.length)), rider: mk("rider", 48), puff: mk("puff", MOST_SMOKES * PUFFS) };
    moving.puff.castShadow = moving.gull.castShadow = moving.puff.receiveShadow = false; moving.puff.material = mist; moving.puff.renderOrder = 5;
    smokes = town.smokes;
    renderer.shadowMap.needsUpdate = stale = true;
    look(dim, null);
    return town;
  }

  // look says what is bright: everything, or only what is asked for.
  function look(bright) {
    dim = bright; stale = true;
    if (town) for (const it of town.items) it.look[0] = !bright ? 0 : it.node ? (bright(it.node) ? 0 : 1) : 0.62;
  }

  // ---- ways and the mark on what is selected ----
  // They are ribbons just over the ground. Those of the chosen resource are
  // drawn a second time, faintly, over whatever stands before them.
  const ribbon = new T.MeshBasicMaterial({ vertexColors: true, side: T.DoubleSide, polygonOffset: true, polygonOffsetFactor: -4, polygonOffsetUnits: -8 });
  const through = new T.MeshBasicMaterial({ vertexColors: true, side: T.DoubleSide, transparent: true, opacity: 0.34, depthTest: false, depthWrite: false });
  let ribbons = [];
  function setWays(list, scale, selected) {
    for (const m of ribbons) scene.remove(m);
    if (ribbons.length) for (const m of ribbons) m.geometry.dispose();
    ribbons = [];
    if (!town) return;
    const px = 1 / (scale * (128 / (PLOT * Math.SQRT2)));          // metres to a pixel of the screen
    const sets = { plain: [[], []], chosen: [[], []] };
    const y = (x, z) => Math.max(0, town.terrain.at(x / PLOT, z / PLOT));
    const strip = (set, ax, az, bx, bz, w, hex, up) => {
      const d = Math.hypot(bx - ax, bz - az); if (d < 0.01) return;
      const nx = (-(bz - az) / d) * w / 2, nz = ((bx - ax) / d) * w / 2, c = linear(hex), n = Math.max(1, Math.ceil(d / 14));
      for (let i = 0; i < n; i++) {
        const p = [ax + ((bx - ax) * i) / n, az + ((bz - az) * i) / n], q = [ax + ((bx - ax) * (i + 1)) / n, az + ((bz - az) * (i + 1)) / n], hp = y(...p) + up, hq = y(...q) + up;
        const v = [[p[0] + nx, hp, p[1] + nz], [p[0] - nx, hp, p[1] - nz], [q[0] - nx, hq, q[1] - nz], [q[0] + nx, hq, q[1] + nz]];
        for (const k of [0, 1, 2, 0, 2, 3]) { set[0].push(...v[k]); set[1].push(...c); }
      }
    };
    const run = (set, pts, w, hex, up, dash) => {
      let at = 0;
      for (let i = 1; i < pts.length; i++) {
        const [a, b] = [pts[i - 1], pts[i]], d = Math.hypot(b[0] - a[0], b[1] - a[1]); if (!d) continue;
        const ux = (b[0] - a[0]) / d, uz = (b[1] - a[1]) / d;
        if (!dash) { strip(set, a[0] - ux * w / 2, a[1] - uz * w / 2, b[0] + ux * w / 2, b[1] + uz * w / 2, w, hex, up); continue; }
        const [on, off] = dash, per = on + off;
        for (let s = -(at % per); s < d; s += per) { const p = Math.max(0, s), q = Math.min(d, s + on); if (q > p) strip(set, a[0] + ux * p, a[1] + uz * p, a[0] + ux * q, a[1] + uz * q, w, hex, up); }
        at += d;
      }
    };
    for (const { points, style, faint, built, chosen } of list) {
      const pts = points.map((p) => { const g = unproject(p.x, p.y); return [g.x * PLOT, g.y * PLOT]; });
      if (pts.length < 2) continue;
      const set = chosen ? sets.chosen : sets.plain, colour = parseInt(style.color.slice(1), 16), pale = (c) => (faint ? tone(c, 0.35) : c);
      if (built) {
        const w = Math.max(5.4, 5 * px), top = { circuit: 0xf0e2bd, vpn: 0xb08a5a, peering: 0xe0d2ae }[built];
        run(set, pts, w * 1.35, pale(built === "circuit" ? GOLD : 0x6d5b4a), 0.42); run(set, pts, w, pale(top), 0.5); run(set, pts, w * 0.25, pale(0xa99a7c), 0.58, [w * 0.7, w * 0.7]);
        continue;
      }
      const w = Math.max(1.5, style.wide * 1.15 * px), dash = style.dash.length ? [(w * style.dash[0]) / style.wide, (w * style.dash[1]) / style.wide] : null;
      run(set, pts, w * 1.9, faint ? 0xd8c59a : PAPER, 0.55); run(set, pts, w, pale(colour), 0.64, dash);
      // An arrowhead where it ends, short of the door.
      const n = pts.length, a = pts[n - 2], b = pts[n - 1], d = Math.hypot(b[0] - a[0], b[1] - a[1]) || 1, ux = (b[0] - a[0]) / d, uz = (b[1] - a[1]) / d, z = w * 2.6, e = Math.min(d * 0.8, 13.5), tx = b[0] - ux * e, tz = b[1] - uz * e;
      for (const [k, c, up] of [[1.45, PAPER, 0.7], [1, pale(colour), 0.78]]) {
        const s = z * k, m = (k - 1) * z * 0.5, l = linear(c);
        for (const [f, r] of [[m + s * 0.2, 0], [m - s, s * 0.62], [m - s, -s * 0.62]]) { const X = tx + ux * f - uz * r, Z = tz + uz * f + ux * r; set[0].push(X, y(X, Z) + up, Z); set[1].push(...l); }
      }
    }
    if (selected) {
      const n = selected, s = n.spot, [x0, z0, w, h] = (s && !n.children.length ? [s.x - 0.02, s.y - 0.02, 1.04, 1.04] : [n.x, n.y, n.w, n.h]).map((v) => v * PLOT), x1 = x0 + w, z1 = z0 + h, t = Math.max(1, 2.6 * px);
      for (const [k, c, up] of [[2, INK, 0.8], [1.15, GOLD, 0.9]]) run(sets.chosen, [[x0, z0], [x1, z0], [x1, z1], [x0, z1], [x0, z0]], t * k, c, up);
    }
    const add = ([p, c], material, order) => {
      if (!p.length) return;
      const m = new T.Mesh(flat([["position", 3, p], ["color", 3, c]]), material); m.renderOrder = order; m.frustumCulled = false; scene.add(m); ribbons.push(m);
    };
    add(sets.plain, ribbon, 2); add(sets.chosen, ribbon, 3); add(sets.chosen, through, 4);
  }

  // ---- what moves ----
  const bare = [0, 1, 1, 0];
  let riders = [];
  function alive(t, cam) {
    clock.value = t;
    if (!life || !cam) return;
    const e0 = cam.eye;
    if (beam) { beam.rotation.y = t * 0.35; beam.visible = !dim && Math.hypot(e0.x - beam.position.x, e0.z - beam.position.z) > 700; }
    const e = cam.eye, count = { ship: 0, dromon: 0 };
    for (const s of life.ships) {
      const p = shipAt(s, t), q = shipAt(s, t + 0.05), m = moving[s.picture], d = Math.hypot(q.x - p.x, q.y - p.y);
      place(m, count[s.picture]++, p.x * PLOT, SEA + p.bob * 0.12, p.y * PLOT, d > 1e-9 ? (q.x - p.x) / d : 1, d > 1e-9 ? -(q.y - p.y) / d : 0, 1.9, bare);
    }
    moving.ship.count = count.ship; moving.dromon.count = count.dromon; push(moving.ship); push(moving.dromon);
    let n = 0;
    for (let f = 0; f < 5; f++) for (const g of life.gulls) { const T0 = t + f * 1.7 + g.r, p = gullAt(g, T0), q = gullAt(g, T0 + 0.1), d = Math.hypot(q.x - p.x, q.y - p.y) || 1; place(moving.gull, n++, p.x * PLOT + f * 7, 16 + p.up * 0.25 + f * 2, p.y * PLOT, (q.x - p.x) / d, -(q.y - p.y) / d, 1.1, bare); }
    moving.gull.count = n; push(moving.gull);
    const many5 = [0, 0, 0, 0, 0], close = e.y < 320;
    if (close) for (const h of life.people) {
      const p = personAt(h, t), X = p.x * PLOT, Z = p.y * PLOT;
      if ((X - e.x) ** 2 + (Z - e.z) ** 2 > 360 * 360) continue;
      const k = +h.picture.slice(-1); place(moving.citizens[k], many5[k]++, X, 0.35 + p.up * 0.05, Z, 1, 0, 1.05, dim ? [0.7, 1, 1, 0] : bare);
    }
    moving.citizens.forEach((m, i) => { m.count = many5[i]; if (many5[i]) push(m); });
    n = 0;
    for (const s of smokes) {
      if (n >= MOST_SMOKES * PUFFS) break;
      const X = s.x * PLOT, Z = s.y * PLOT, d2 = (X - e.x) ** 2 + (Z - e.z) ** 2;
      if (d2 > (s.dark ? 1800 : 500) ** 2 || (dim && !(s.node && dim(s.node)))) continue;
      for (let i = 0; i < PUFFS; i++) {
        const k = ((((t / (s.dark ? 7 : 5) + i / PUFFS + s.x * 0.37) % 1) + 1) % 1), size = (s.dark ? 2.2 : 0.8) * (0.5 + k * 1.7);
        place(moving.puff, n++, X + Math.sin(k * 4 + i) * 0.8 + k * (s.dark ? 9 : 4), s.up + k * (s.dark ? 24 : 9), Z - k * 3, 1, 0, size, [0, 1, (s.dark ? 0.75 : 0.42) * (1 - k) * Math.min(1, k * 8), s.dark ? 0.82 : 0.05]);
      }
    }
    moving.puff.count = n; push(moving.puff);
    n = 0;
    for (const r of riders.slice(0, 48)) {
      const g = unproject(r.x, r.y), X = g.x * PLOT, Z = g.y * PLOT, away = Math.hypot(X - e.x, e.y, Z - e.z), a = unproject(Math.cos(r.angle), Math.sin(r.angle) ), d = Math.hypot(a.x, a.y) || 1;
      place(moving.rider, n++, X, Math.max(0, town.terrain.at(g.x, g.y)) + 0.5, Z, a.x / d, -a.y / d, riderSize(away), bare);
    }
    moving.rider.count = n; push(moving.rider);
  }

  // ---- the picture ----
  const frustum = new T.Frustum(), pm = new T.Matrix4(), ball = new T.Sphere(), eye = new T.Vector3(), at = new T.Vector3();
  let seen = "";
  function sort(cam) {
    const id = [cam.eye.x, cam.eye.y, cam.eye.z, cam.look.x, cam.look.y, cam.look.z, cam.view.width, cam.view.height, cam.shift].join();
    if (id === seen && !stale) return;
    seen = id; stale = false;
    pm.multiplyMatrices(camera.projectionMatrix, camera.matrixWorldInverse); frustum.setFromProjectionMatrix(pm);
    const e = cam.eye;
    for (const g of groups) {
      // From very high up the shadow of a tree is less than a pixel.
      if (PROPS[g.kind]) g.far.castShadow = cam.dist < 1800 && PROPS[g.kind] > 1000;
      let a = 0, b = 0, c = 0;
      const room = g.near ? g.near.instanceMatrix.count : 0;
      for (const it of g.list) {
        const dx = it.X - e.x, dz = it.Z - e.z, dy = it.up - e.y, d = Math.sqrt(dx * dx + dy * dy + dz * dz);
        if (d > g.until) continue;
        ball.center.set(it.X, it.up, it.Z); ball.radius = g.reach * it.scale * Math.max(1, it.tall) + (d < 700 ? 90 : 0); // the shadow of what is just outside still falls inside
        if (!frustum.intersectsSphere(ball)) continue;
        if (g.near && d < g.within && a < room) place(g.near, a++, it.X, it.up, it.Z, it.c, it.s, it.scale, it.look, it.tall);
        else if (g.mass && d > MASS) place(g.mass, c++, it.X, it.up, it.Z, it.c, it.s, it.scale, it.look, it.tall);
        else place(g.far, b++, it.X, it.up, it.Z, it.c, it.s, it.scale, it.look, it.tall);
      }
      if (g.near) { g.near.count = a; if (a) push(g.near); }
      if (g.mass) { g.mass.count = c; if (c) push(g.mass); }
      g.far.count = b; if (b) push(g.far);
    }
  }

  function draw(cam) {
    if (lost || !town) return;
    const { eye: e, look: l, view, dist } = cam;
    camera.fov = (cam.fov * 180) / Math.PI; camera.aspect = view.width / view.height;
    camera.near = Math.min(30, Math.max(0.4, (e.y - town.heights.floor(e.x / PLOT, e.z / PLOT)) * 0.25)); camera.far = 26000;
    camera.position.copy(eye.set(e.x, e.y, e.z)); camera.lookAt(at.set(l.x, l.y, l.z));
    camera.updateProjectionMatrix();
    camera.projectionMatrix.elements[8] = (-2 * cam.shift) / view.width; camera.projectionMatrixInverse.copy(camera.projectionMatrix).invert();
    camera.updateMatrixWorld();
    scene.fog.near = 120 + dist * 0.75; scene.fog.far = 4800 + dist * 3; sea.uniforms.uFog.value.set(scene.fog.near, scene.fog.far, 0);
    sun.shadow.camera.far = Math.min(4200, 420 + dist * 2.4);
    sort(cam);
    renderer.info.reset();
    renderer.render(scene, camera);
  }

  // portrait draws one building for the legend, in a corner of the canvas
  // that the next picture covers again.
  function portrait(kind, roof, w = 192, h = 220) {
    const s = shape(kind, roof, 0, true), stage = new T.Scene(), m = many(s, 1), c = new T.PerspectiveCamera(24, w / h, 1, 2000), r = Math.max(9, s.top * 0.62, s.wide * 0.98);
    place(m, 0, 0, 0, 0, 1, 0, 1, bare); m.count = 1; push(m);
    const day = new T.SunLight(0xffdca6, 3.4); day.position.set(...SUN);
    stage.background = new T.Color(0xdcb964); stage.add(m, day, new T.HemisphereLight(0xcfd9f2, 0xb08a5c, 1.6));
    c.position.set(r * 3.6, r * 2.9, r * 4.6); c.lookAt(0, s.top * 0.42, 0);
    const k = renderer.getPixelRatio();
    renderer.setViewport(0, 0, w / k, h / k); renderer.setScissor(0, 0, w / k, h / k); renderer.setScissorTest(true);
    renderer.render(stage, c);
    const out = Object.assign(document.createElement("canvas"), { width: w, height: h });
    out.getContext("2d").drawImage(canvas, 0, canvas.height - h, w, h, 0, 0, w, h);
    renderer.setScissorTest(false); renderer.setViewport(0, 0, canvas.width / k, canvas.height / k);
    forget(m); day.dispose();
    return out;
  }

  const api = {
    setModel, setWays, look, alive, draw, canvas, portrait, world: true, onRestored: null,
    riders: (list) => { riders = list; },
    town: () => town,
    pick(cam, sx, sy) {
      const d = cam.ray(sx, sy); let best = null, near = Infinity;
      for (const b of town.boxes) {
        if (!b.node) continue;
        const far = hitBox(cam.eye, d, { x0: b.x * PLOT, x1: (b.x + b.w) * PLOT, z0: b.y * PLOT, z1: (b.y + b.h) * PLOT, top: b.top });
        if (far < near) { near = far; best = b.node; }
      }
      return best;
    },
    renderer: () => "webgl (three.js)",
    cost: () => ({ calls: renderer.info.render.calls, triangles: renderer.info.render.triangles }),
    finish: () => { const g = renderer.getContext(); g.readPixels(0, 0, 1, 1, g.RGBA, g.UNSIGNED_BYTE, new Uint8Array(4)); },
    resize(w, h) { renderer.setPixelRatio(Math.min(small ? 1.5 : 2, window.devicePixelRatio || 1)); renderer.setSize(Math.max(1, w), Math.max(1, h)); stale = true; },
  };
  return api;
}

// A rider is as big as life close by, and big enough to be seen from far.
export const riderSize = (away) => Math.min(26, Math.max(1.1, away / 75));
export const pointOf = (x, z) => project(x / PLOT, z / PLOT);
