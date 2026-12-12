package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/forgeplex/appkit/internal/dbaccess"
	"github.com/jackc/pgx/v5"
)

func init() {
	register(Command{Name: "db-access", Summary: "校验、渲染 PostgreSQL 权限声明或只读核验实际权限", Run: runDBAccess})
}

func runDBAccess(args []string) error { return dbAccess(args, os.Stdout, os.Stderr) }

func dbAccess(args []string, out, diagnostics io.Writer) error {
	if len(args) == 0 {
		return errors.New("用法: appkit db-access <validate|render|check|verify> [flags]")
	}
	f := flag.NewFlagSet("db-access "+args[0], flag.ContinueOnError)
	f.SetOutput(diagnostics)
	manifestPath := f.String("manifest", "db/access.yaml", "数据库权限 manifest")
	switch args[0] {
	case "verify":
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New("db-access verify 不接受位置参数")
		}
		m, err := dbaccess.LoadFile(*manifestPath)
		if err != nil {
			return err
		}
		dsn := os.Getenv("APPKIT_DB_ACCESS_URL")
		if strings.TrimSpace(dsn) == "" {
			return errors.New("请用 APPKIT_DB_ACCESS_URL 显式指定核验目标和实际应用身份")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return errors.New("数据库权限核验连接失败，请检查目标、登录身份与连接配置")
		}
		defer conn.Close(ctx)
		report, err := dbaccess.Verify(ctx, conn, *m)
		if err != nil {
			return errors.New("只读目录核验未完成，请检查 PostgreSQL 版本、对象和目录访问权限")
		}
		if err = json.NewEncoder(out).Encode(report); err != nil {
			return err
		}
		if len(report.Differences) > 0 {
			return fmt.Errorf("数据库权限与声明有 %d 项差异", len(report.Differences))
		}
		return nil
	case "validate":
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New("db-access validate 不接受位置参数")
		}
		m, err := dbaccess.LoadFile(*manifestPath)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "数据库权限 manifest 有效：service=%s login=%s permission=%s\n", m.Service, m.Roles.Login.Name, m.Roles.Permission.Name)
		return nil
	case "render":
		outputPath := f.String("out", "", "新 SQL 文件；省略则写 stdout（已有文件绝不覆盖）")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New("db-access render 不接受位置参数")
		}
		sql, err := loadAndRenderAccess(*manifestPath)
		if err != nil {
			return err
		}
		if *outputPath == "" {
			_, err = out.Write(sql)
			return err
		}
		return writeNewAccessSQL(*outputPath, sql)
	case "check":
		sqlPath := f.String("sql", "", "待比对的生成 SQL 文件（只查生成物漂移，不连接数据库）")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 || *sqlPath == "" {
			return errors.New("db-access check 需要 -sql，且不接受位置参数")
		}
		want, err := loadAndRenderAccess(*manifestPath)
		if err != nil {
			return err
		}
		got, err := os.ReadFile(*sqlPath)
		if err != nil {
			return fmt.Errorf("读取生成 SQL %s: %w", *sqlPath, err)
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("数据库权限 SQL 漂移：%s 与 %s 当前期望输出不一致；生成新的追加 migration，不要覆盖已应用 migration", *sqlPath, *manifestPath)
		}
		fmt.Fprintf(out, "数据库权限 SQL 无漂移：%s\n", *sqlPath)
		return nil
	default:
		return fmt.Errorf("未知 db-access 子命令 %q（可用: validate|render|check|verify）", args[0])
	}
}

func loadAndRenderAccess(path string) ([]byte, error) {
	m, err := dbaccess.LoadFile(path)
	if err != nil {
		return nil, err
	}
	return dbaccess.RenderSQL(*m)
}

func writeNewAccessSQL(path string, data []byte) error {
	requestedParent := filepath.Dir(path)
	return publishAccessSQL(requestedParent, filepath.Base(path), data)
}
