package main

import (
	"flag"
	"fmt"
	"io"
	"mime"
	"os"

	"github.com/tonymet/gcloud-go/github"
	"github.com/tonymet/gcloud-go/kms"
	"github.com/tonymet/gcloud-go/misc"
	_ "golang.org/x/crypto/x509roots/fallback"
)

func init() {
	mime.AddExtensionType(".sig", "application/octet-stream")
	mime.AddExtensionType(".gz", "application/x-gtar-compressed")
	mime.AddExtensionType(".tar.gz", "application/x-gtar-compressed")
}

type cliDeps struct {
	setObject        func(bucket, object, contents string) error
	syncDown         func(bucket, prefix string)
	getActiveVersion func(bucket, object string) string
	getObjectStdout  func(bucket, object string)
	pubSubPush       func(project, topic string, object any) error
	githubRelease    func(args github.GithubArgs) error
	signAsymmetric   func(w io.Writer, name string, message io.Reader) error
}

func defaultDeps() cliDeps {
	return cliDeps{
		setObject:        misc.SetObject,
		syncDown:         misc.SyncDown,
		getActiveVersion: misc.GetActiveVersion,
		getObjectStdout:  misc.GetObjectStdout,
		pubSubPush:       misc.PubSubPush,
		githubRelease:    misc.GithubRelease,
		signAsymmetric:   kms.SignAsymmetric,
	}
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr, defaultDeps()); err != nil {
		panic(err)
	}
}

func run(args []string, stdout, stderr io.Writer, deps cliDeps) error {
	if len(args) == 0 {
		return fmt.Errorf("missing subcommand")
	}

	switch args[0] {
	case "set-object":
		if len(args) < 4 {
			return fmt.Errorf("usage: set-object <bucket> <object> <contents>")
		}
		return deps.setObject(args[1], args[2], args[3])
	case "sync-down":
		if len(args) < 3 {
			return fmt.Errorf("usage: sync-down <bucket> <prefix>")
		}
		deps.syncDown(args[1], args[2])
		return nil
	case "active-version":
		if len(args) < 3 {
			return fmt.Errorf("usage: active-version <bucket> <object>")
		}
		fmt.Fprintf(stdout, "%s\n", deps.getActiveVersion(args[1], args[2]))
		return nil
	case "get-object":
		if len(args) < 3 {
			return fmt.Errorf("usage: get-object <bucket> <object>")
		}
		deps.getObjectStdout(args[1], args[2])
		return nil
	case "pub-sub-build":
		if len(args) < 4 {
			return fmt.Errorf("usage: pub-sub-build <project> <topic> <version>")
		}
		bc := misc.BuildCommand{Command: "docker-build", Version: args[3]}
		return deps.pubSubPush(args[1], args[2], bc)
	case "github-release":
		var ghArgs github.GithubArgs
		ghArgs.Token = os.Getenv("GH_TOKEN")
		fs := flag.NewFlagSet("github-release", flag.ContinueOnError)
		fs.SetOutput(stderr)
		fs.StringVar(&ghArgs.Repo, "repo", "", "name of repo")
		fs.StringVar(&ghArgs.Owner, "owner", "", "name of user")
		fs.StringVar(&ghArgs.File, "file", "", "path to file")
		fs.StringVar(&ghArgs.Commit, "commit", "", "full commit sha")
		fs.StringVar(&ghArgs.Tag, "tag", "", "tag")
		fs.StringVar(&ghArgs.KeyPath, "k", "", "kms keypath")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		err := deps.githubRelease(ghArgs)
		if err == misc.ErrReleaseExists {
			fmt.Fprintln(stderr, "Release Exists: "+ghArgs.Tag)
			return nil
		}
		return err
	case "kms-sign":
		var kmsArgs misc.KMSArgs
		fs := flag.NewFlagSet("kms-sign", flag.ContinueOnError)
		fs.SetOutput(stderr)
		fs.StringVar(&kmsArgs.Filename, "file", "", "path to input file")
		fs.StringVar(&kmsArgs.Output, "out", "", "path to output signature")
		fs.StringVar(&kmsArgs.Keypath, "k", "", "kms keypath")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return signAsymmetricExec(kmsArgs, deps.signAsymmetric)
	default:
		return fmt.Errorf("invalid argument %s ", args[0])
	}
}

func signAsymmetricExec(args misc.KMSArgs, signFn func(io.Writer, string, io.Reader) error) error {
	outputWriter, err := os.Create(args.Output)
	if err != nil {
		return err
	}
	defer outputWriter.Close()
	inputReader, err := os.Open(args.Filename)
	if err != nil {
		return err
	}
	defer inputReader.Close()
	return signFn(outputWriter, args.Keypath, inputReader)
}
