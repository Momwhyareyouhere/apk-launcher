/* Force-included into every C file of a release build (packaging/build.sh).
 *
 * A new glibc adds new versions of some functions (the math below got new,
 * faster ones in glibc 2.35-2.44; _GNU_SOURCE switches strtol and sscanf to
 * their C23 versions, glibc 2.38). A program linked against them does not
 * start on a system with an older glibc. These lines link the old versions
 * instead, which every glibc on x86-64 has: the programs then run on any
 * Linux from about 2018 on, and in the Flatpak runtime.
 *
 * The C23 strtol/sscanf differ only in also reading "0b101" binary numbers,
 * which nothing here uses. */
#ifndef APK_LAUNCHER_GLIBC_COMPAT_H
#define APK_LAUNCHER_GLIBC_COMPAT_H
#if defined(__x86_64__) && defined(__GNUC__) && !defined(__ASSEMBLER__) && !defined(__clang_analyzer__)
#define GLIBC_OLD(name, old) __asm__(".symver " #name "," #old "@GLIBC_2.2.5");
GLIBC_OLD(cosh, cosh)
GLIBC_OLD(sinh, sinh)
GLIBC_OLD(coshf, coshf)
GLIBC_OLD(sinhf, sinhf)
GLIBC_OLD(acosf, acosf)
GLIBC_OLD(asinf, asinf)
GLIBC_OLD(atan2f, atan2f)
GLIBC_OLD(log10f, log10f)
GLIBC_OLD(remainderf, remainderf)
GLIBC_OLD(sqrtf, sqrtf)
GLIBC_OLD(hypot, hypot)
GLIBC_OLD(hypotf, hypotf)
GLIBC_OLD(fmod, fmod)
GLIBC_OLD(fmodf, fmodf)
GLIBC_OLD(__isoc23_strtol, strtol)
GLIBC_OLD(__isoc23_strtoll, strtoll)
GLIBC_OLD(__isoc23_strtoul, strtoul)
GLIBC_OLD(__isoc23_strtoull, strtoull)
GLIBC_OLD(__isoc23_sscanf, sscanf)
#undef GLIBC_OLD
#endif
#endif
